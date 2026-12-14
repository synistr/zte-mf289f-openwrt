package transport

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// ShellResult holds the result of executing a shell command on a router.
type ShellResult struct {
	ExitCode int
	Stdout   string
	Stderr   string
	Bytes    int64
	MD5      string
	SHA256   string
	Duration time.Duration
}

// Runner executes shell commands on a router (e.g. via SSH or a mock in tests).
type Runner interface {
	// Run executes cmd on the router and returns combined/separated output.
	Run(ctx context.Context, cmd string) (*ShellResult, error)
	// Stream executes cmd on the router and streams binary-safe stdout into dst,
	// computing exact byte count, MD5, and SHA-256 on the fly.
	Stream(ctx context.Context, cmd string, dst io.Writer) (*ShellResult, error)
	// Mode describes the transport mode (e.g. "ssh").
	Mode() string
}

// SSHConfig configures a pure-Go SSH connection to OpenWrt (Dropbear) or stock SSH.
type SSHConfig struct {
	Host              string
	Port              int
	User              string
	Password          string
	PrivateKeyPath    string
	ConnectTimeout    time.Duration
	CommandTimeout    time.Duration
	KeepAliveInterval time.Duration
	KeepAliveCountMax int
	OnHostKey         func(fingerprint string)
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]byte, b.buf.Len())
	copy(out, b.buf.Bytes())
	return out
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// SSHRunner implements Runner over golang.org/x/crypto/ssh.
// It supports OpenWrt's passwordless first-boot root login (none/empty password)
// and intentionally ignores ephemeral host-key changes between initramfs and permanent boots
// while still reporting the SHA-256 fingerprint via OnHostKey.
type SSHRunner struct {
	cfg SSHConfig
	mu  sync.Mutex
}

// NewSSHRunner creates an SSHRunner with safe defaults for OpenWrt (root@192.168.1.1:22).
func NewSSHRunner(cfg SSHConfig) *SSHRunner {
	if cfg.Host == "" {
		cfg.Host = "192.168.1.1"
	}
	if cfg.Port == 0 {
		cfg.Port = 22
	}
	if cfg.User == "" {
		cfg.User = "root"
	}
	if cfg.ConnectTimeout <= 0 {
		cfg.ConnectTimeout = 8 * time.Second
	}
	if cfg.CommandTimeout <= 0 {
		cfg.CommandTimeout = 120 * time.Second
	}
	if cfg.KeepAliveInterval == 0 {
		cfg.KeepAliveInterval = 5 * time.Second
	}
	if cfg.KeepAliveCountMax == 0 {
		cfg.KeepAliveCountMax = 3
	}
	return &SSHRunner{cfg: cfg}
}

// startKeepalive sends RFC 4254 keepalive@openssh.com global requests at
// KeepAliveInterval and closes client if the peer fails to reply within
// KeepAliveCountMax * KeepAliveInterval (mirroring OpenSSH ServerAliveInterval=5
// and ServerAliveCountMax=3). This detects half-open TCP sockets promptly when
// sysupgrade reboots the router without delivering a TCP FIN.
func (r *SSHRunner) startKeepalive(client *ssh.Client) func() {
	interval := r.cfg.KeepAliveInterval
	maxMissed := r.cfg.KeepAliveCountMax
	if interval <= 0 || maxMissed <= 0 {
		return func() {}
	}
	stopCh := make(chan struct{})
	var once sync.Once
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		replyTimeout := time.Duration(maxMissed) * interval
		for {
			select {
			case <-stopCh:
				return
			case <-ticker.C:
				replyCh := make(chan error, 1)
				go func() {
					_, _, err := client.SendRequest("keepalive@openssh.com", true, nil)
					replyCh <- err
				}()
				timer := time.NewTimer(replyTimeout)
				select {
				case <-stopCh:
					timer.Stop()
					return
				case err := <-replyCh:
					timer.Stop()
					if err != nil {
						_ = client.Close()
						return
					}
				case <-timer.C:
					_ = client.Close()
					return
				}
			}
		}
	}()
	return func() {
		once.Do(func() { close(stopCh) })
	}
}

func (r *SSHRunner) Mode() string { return "ssh" }

// Addr returns host:port for this SSHRunner.
func (r *SSHRunner) Addr() string {
	return net.JoinHostPort(r.cfg.Host, fmt.Sprintf("%d", r.cfg.Port))
}

func (r *SSHRunner) dial(ctx context.Context) (*ssh.Client, error) {
	var auths []ssh.AuthMethod

	if r.cfg.PrivateKeyPath != "" {
		keyBytes, err := os.ReadFile(r.cfg.PrivateKeyPath)
		if err != nil {
			return nil, fmt.Errorf("read SSH private key: %w", err)
		}
		signer, err := ssh.ParsePrivateKey(keyBytes)
		if err != nil {
			return nil, fmt.Errorf("parse SSH private key: %w", err)
		}
		auths = append(auths, ssh.PublicKeys(signer))
	}

	// Support both empty-password first-boot Dropbear and configured passwords.
	auths = append(auths,
		ssh.Password(r.cfg.Password),
		ssh.KeyboardInteractive(func(user, instruction string, questions []string, echos []bool) ([]string, error) {
			answers := make([]string, len(questions))
			for i := range questions {
				answers[i] = r.cfg.Password
			}
			return answers, nil
		}),
	)

	clientCfg := &ssh.ClientConfig{
		User: r.cfg.User,
		Auth: auths,
		HostKeyCallback: func(hostname string, remote net.Addr, key ssh.PublicKey) error {
			if r.cfg.OnHostKey != nil {
				r.cfg.OnHostKey(ssh.FingerprintSHA256(key))
			}
			return nil
		},
		Timeout: r.cfg.ConnectTimeout,
	}

	dialer := &net.Dialer{Timeout: r.cfg.ConnectTimeout}
	rawConn, err := dialer.DialContext(ctx, "tcp", r.Addr())
	if err != nil {
		return nil, fmt.Errorf("TCP connect %s failed: %w", r.Addr(), err)
	}

	// The handshake can stall before we have an SSH client to cancel.
	deadline := time.Now().Add(r.cfg.ConnectTimeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = rawConn.SetDeadline(deadline)
	stop := context.AfterFunc(ctx, func() { _ = rawConn.Close() })
	defer stop()

	c, chans, reqs, err := ssh.NewClientConn(rawConn, r.Addr(), clientCfg)
	if err != nil {
		_ = rawConn.Close()
		return nil, fmt.Errorf("SSH handshake %s failed: %w", r.Addr(), err)
	}
	_ = rawConn.SetDeadline(time.Time{})
	return ssh.NewClient(c, chans, reqs), nil
}

// Uploader streams local files or in-memory payloads to a remote path on the router.
type Uploader interface {
	UploadFile(ctx context.Context, localPath, remotePath string, onProgress func(sent, total int64)) (size int64, fileMD5, fileSHA256 string, err error)
	UploadBytes(ctx context.Context, data []byte, remotePath string) (size int64, fileMD5, fileSHA256 string, err error)
}

// WaitForTCP polls host:port until a TCP connection succeeds or ctx is canceled.
func WaitForTCP(ctx context.Context, host string, port int, pollInterval time.Duration) error {
	if pollInterval <= 0 {
		pollInterval = 2 * time.Second
	}
	for {
		if err := ProbeTCP(ctx, host, port, 3*time.Second); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pollInterval):
		}
	}
}

// ProbeTCP checks if host:port accepts a TCP connection within timeout.
func ProbeTCP(ctx context.Context, host string, port int, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	d := &net.Dialer{Timeout: timeout}
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, fmt.Sprintf("%d", port)))
	if err != nil {
		return err
	}
	_ = conn.Close()
	return nil
}

// Opening a session can block even after the handshake succeeds. Apply the
// same cancellation and keepalive policy to channel setup and the command.
func (r *SSHRunner) openSession(ctx context.Context) (*ssh.Session, func(), error) {
	client, err := r.dial(ctx)
	if err != nil {
		return nil, nil, err
	}
	stopCancel := context.AfterFunc(ctx, func() { _ = client.Close() })
	stopKeepalive := r.startKeepalive(client)
	cleanup := func() {
		stopKeepalive()
		stopCancel()
		_ = client.Close()
	}
	sess, err := client.NewSession()
	if err != nil {
		cleanup()
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		return nil, nil, fmt.Errorf("SSH new session: %w", err)
	}
	return sess, cleanup, nil
}

// Run executes cmd over SSH and captures stdout and stderr.
func (r *SSHRunner) Run(ctx context.Context, cmd string) (*ShellResult, error) {
	if strings.ContainsRune(cmd, 0) {
		return nil, errors.New("command contains NUL byte")
	}
	if r.cfg.CommandTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, r.cfg.CommandTimeout)
		defer cancel()
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	start := time.Now()
	sess, cleanup, err := r.openSession(ctx)
	if err != nil {
		return nil, err
	}
	defer cleanup()

	var stdoutBuf, stderrBuf lockedBuffer
	sess.Stdout = &stdoutBuf
	sess.Stderr = &stderrBuf

	done := make(chan error, 1)
	go func() {
		done <- sess.Run(cmd)
	}()

	var canceledErr error
	select {
	case <-ctx.Done():
		canceledErr = ctx.Err()
		select {
		case <-done:
		case <-time.After(time.Second):
		}
	case err = <-done:
	}

	stdoutBytes := stdoutBuf.Bytes()
	res := &ShellResult{
		Stdout:   string(stdoutBytes),
		Stderr:   stderrBuf.String(),
		Bytes:    int64(len(stdoutBytes)),
		Duration: time.Since(start),
	}
	m := md5.Sum(stdoutBytes)
	s := sha256.Sum256(stdoutBytes)
	res.MD5 = hex.EncodeToString(m[:])
	res.SHA256 = hex.EncodeToString(s[:])

	if canceledErr == nil && err != nil {
		canceledErr = ctx.Err()
	}
	if canceledErr != nil {
		res.ExitCode = -1
		return res, canceledErr
	}
	if err != nil {
		var exitErr *ssh.ExitError
		if errors.As(err, &exitErr) {
			res.ExitCode = exitErr.ExitStatus()
			return res, nil
		}
		var missingErr *ssh.ExitMissingError
		if errors.As(err, &missingErr) {
			res.ExitCode = -1
			return res, err
		}
		res.ExitCode = -1
		return res, err
	}
	return res, nil
}

// Stream executes cmd over SSH and streams raw stdout bytes to dst while hashing.
func (r *SSHRunner) Stream(ctx context.Context, cmd string, dst io.Writer) (*ShellResult, error) {
	if strings.ContainsRune(cmd, 0) {
		return nil, errors.New("command contains NUL byte")
	}
	if r.cfg.CommandTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, r.cfg.CommandTimeout)
		defer cancel()
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	start := time.Now()
	sess, cleanup, err := r.openSession(ctx)
	if err != nil {
		return nil, err
	}
	defer cleanup()

	stdoutPipe, err := sess.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("SSH stdout pipe: %w", err)
	}
	var stderrBuf lockedBuffer
	sess.Stderr = &stderrBuf

	if err := sess.Start(cmd); err != nil {
		return nil, fmt.Errorf("SSH start command: %w", err)
	}

	md5h := md5.New()
	sha256h := sha256.New()
	mw := io.MultiWriter(dst, md5h, sha256h)

	type copyRes struct {
		n   int64
		err error
	}
	copyCh := make(chan copyRes, 1)
	go func() {
		n, cerr := io.Copy(mw, stdoutPipe)
		copyCh <- copyRes{n: n, err: cerr}
	}()

	var copied int64
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case cr := <-copyCh:
		copied = cr.n
		if cr.err != nil {
			_ = sess.Close()
			return nil, fmt.Errorf("SSH stream read: %w", cr.err)
		}
	}

	waitErr := sess.Wait()
	res := &ShellResult{
		Stderr:   stderrBuf.String(),
		Bytes:    copied,
		MD5:      hex.EncodeToString(md5h.Sum(nil)),
		SHA256:   hex.EncodeToString(sha256h.Sum(nil)),
		Duration: time.Since(start),
	}
	if waitErr != nil {
		var exitErr *ssh.ExitError
		if errors.As(waitErr, &exitErr) {
			res.ExitCode = exitErr.ExitStatus()
			return res, nil
		}
		return res, waitErr
	}
	return res, nil
}

// UploadFile streams a local file over SSH stdin into remotePath using `cat > <remotePath>`
// (works on all OpenWrt Dropbear images without requiring sftp-server or legacy scp).
// It returns the number of bytes written and the local MD5/SHA256 hashes.
func (r *SSHRunner) UploadFile(ctx context.Context, localPath, remotePath string, onProgress func(sent, total int64)) (size int64, fileMD5, fileSHA256 string, err error) {
	if strings.ContainsRune(remotePath, 0) {
		return 0, "", "", errors.New("remote path contains NUL byte")
	}
	f, err := os.Open(localPath)
	if err != nil {
		return 0, "", "", fmt.Errorf("open local file: %w", err)
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return 0, "", "", fmt.Errorf("stat local file: %w", err)
	}
	total := st.Size()

	if r.cfg.CommandTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, r.cfg.CommandTimeout)
		defer cancel()
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	sess, cleanup, err := r.openSession(ctx)
	if err != nil {
		return 0, "", "", err
	}
	defer cleanup()

	stdinPipe, err := sess.StdinPipe()
	if err != nil {
		return 0, "", "", fmt.Errorf("SSH stdin pipe: %w", err)
	}
	var stderrBuf lockedBuffer
	sess.Stderr = &stderrBuf

	cmd := fmt.Sprintf("cat > %s", ShellQuote(remotePath))
	if err := sess.Start(cmd); err != nil {
		return 0, "", "", fmt.Errorf("SSH start upload: %w", err)
	}

	md5h := md5.New()
	sha256h := sha256.New()
	buf := make([]byte, 32*1024)
	var sent int64
	lastReport := time.Now()

	for {
		select {
		case <-ctx.Done():
			_ = stdinPipe.Close()
			_ = sess.Close()
			return sent, "", "", ctx.Err()
		default:
		}
		nr, rerr := f.Read(buf)
		if nr > 0 {
			chunk := buf[:nr]
			if _, werr := stdinPipe.Write(chunk); werr != nil {
				_ = stdinPipe.Close()
				return sent, "", "", fmt.Errorf("SSH upload write: %w (stderr=%s)", werr, strings.TrimSpace(stderrBuf.String()))
			}
			_, _ = md5h.Write(chunk)
			_, _ = sha256h.Write(chunk)
			sent += int64(nr)
			if onProgress != nil && (time.Since(lastReport) >= 150*time.Millisecond || sent == total) {
				onProgress(sent, total)
				lastReport = time.Now()
			}
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			_ = stdinPipe.Close()
			return sent, "", "", fmt.Errorf("read local file: %w", rerr)
		}
	}

	if err := stdinPipe.Close(); err != nil {
		return sent, "", "", fmt.Errorf("close SSH stdin: %w", err)
	}
	if err := sess.Wait(); err != nil {
		return sent, "", "", fmt.Errorf("SSH upload failed: %w (stderr=%s)", err, strings.TrimSpace(stderrBuf.String()))
	}
	if sent != total {
		return sent, "", "", fmt.Errorf("upload byte count mismatch: sent %d != expected %d", sent, total)
	}
	return sent, hex.EncodeToString(md5h.Sum(nil)), hex.EncodeToString(sha256h.Sum(nil)), nil
}

// UploadBytes streams an in-memory byte slice over SSH stdin into remotePath via `cat > <remotePath>`.
func (r *SSHRunner) UploadBytes(ctx context.Context, data []byte, remotePath string) (size int64, fileMD5, fileSHA256 string, err error) {
	if strings.ContainsRune(remotePath, 0) {
		return 0, "", "", errors.New("remote path contains NUL byte")
	}
	if r.cfg.CommandTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, r.cfg.CommandTimeout)
		defer cancel()
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	sess, cleanup, err := r.openSession(ctx)
	if err != nil {
		return 0, "", "", err
	}
	defer cleanup()

	stdinPipe, err := sess.StdinPipe()
	if err != nil {
		return 0, "", "", fmt.Errorf("SSH stdin pipe: %w", err)
	}
	var stderrBuf lockedBuffer
	sess.Stderr = &stderrBuf

	cmd := fmt.Sprintf("cat > %s", ShellQuote(remotePath))
	if err := sess.Start(cmd); err != nil {
		return 0, "", "", fmt.Errorf("SSH start upload: %w", err)
	}

	writeErrCh := make(chan error, 1)
	go func() {
		_, werr := io.Copy(stdinPipe, bytes.NewReader(data))
		cerr := stdinPipe.Close()
		if werr != nil {
			writeErrCh <- werr
			return
		}
		writeErrCh <- cerr
	}()

	select {
	case <-ctx.Done():
		_ = stdinPipe.Close()
		_ = sess.Close()
		return 0, "", "", ctx.Err()
	case werr := <-writeErrCh:
		if werr != nil {
			_ = sess.Close()
			return 0, "", "", fmt.Errorf("SSH upload bytes: %w (stderr=%s)", werr, strings.TrimSpace(stderrBuf.String()))
		}
	}

	if err := sess.Wait(); err != nil {
		return 0, "", "", fmt.Errorf("SSH upload bytes wait: %w (stderr=%s)", err, strings.TrimSpace(stderrBuf.String()))
	}
	m := md5.Sum(data)
	s := sha256.Sum256(data)
	return int64(len(data)), hex.EncodeToString(m[:]), hex.EncodeToString(s[:]), nil
}

// LocalIPForTarget discovers the local IPv4 address that the OS routes toward targetIP.
func LocalIPForTarget(targetIP string) (string, error) {
	if targetIP == "" {
		targetIP = "192.168.0.1"
	}
	conn, err := net.DialTimeout("udp4", net.JoinHostPort(targetIP, "80"), 2*time.Second)
	if err != nil {
		return "", fmt.Errorf("determine local LAN IP toward %s: %w", targetIP, err)
	}
	defer conn.Close()
	addr, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok || addr.IP == nil {
		return "", errors.New("unexpected local UDP address type")
	}
	return addr.IP.String(), nil
}

// ShellQuote safely single-quotes a string for POSIX /bin/sh.
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// RandomHex returns n random bytes hex-encoded (2*n characters).
func RandomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// LANRelayServer is a temporary, token-protected HTTP server bound to the PC's LAN IP
// so a router running any root shell (UART, SSH, Telnet, etc.) can pull verified scripts/images
// via `curl` and stream binary MTD backups or status telemetry back to the PC safely.
type LANRelayServer struct {
	mu        sync.RWMutex
	closeOnce sync.Once
	ln        net.Listener
	srv       *http.Server
	baseURL   string
	token     string
	files     map[string]relayFile
	putHooks  map[string]func(w http.ResponseWriter, r *http.Request)
}

type relayFile struct {
	contentType string
	path        string // if set, stream from disk
	data        []byte // otherwise serve from memory
}

// NewLANRelayServer starts an ephemeral HTTP listener on localIP:0 (if localIP is empty,
// auto-detects the local IPv4 toward routerIP).
func NewLANRelayServer(localIP, routerIP string) (*LANRelayServer, error) {
	if localIP == "" {
		var err error
		localIP, err = LocalIPForTarget(routerIP)
		if err != nil {
			return nil, err
		}
	}
	tok, err := RandomHex(12)
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp4", net.JoinHostPort(localIP, "0"))
	if err != nil {
		return nil, fmt.Errorf("listen LAN relay on %s:0: %w", localIP, err)
	}

	r := &LANRelayServer{
		ln:       ln,
		token:    tok,
		baseURL:  "http://" + ln.Addr().String(),
		files:    make(map[string]relayFile),
		putHooks: make(map[string]func(w http.ResponseWriter, r *http.Request)),
	}
	r.srv = &http.Server{
		Handler:           r,
		ReadHeaderTimeout: 15 * time.Second,
	}
	go func() {
		_ = r.srv.Serve(ln)
	}()
	return r, nil
}

// BaseURL returns the http://<lan-ip>:<port> address reachable from the router.
func (r *LANRelayServer) BaseURL() string { return r.baseURL }

// Token returns the random path prefix guarding this relay session.
func (r *LANRelayServer) Token() string { return r.token }

// RegisterBytes exposes an in-memory payload at /<token>/<name> and returns its full URL.
func (r *LANRelayServer) RegisterBytes(name, contentType string, data []byte) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	clean := strings.TrimPrefix(name, "/")
	r.files[clean] = relayFile{contentType: contentType, data: append([]byte(nil), data...)}
	return fmt.Sprintf("%s/%s/%s", r.baseURL, r.token, clean)
}

// RegisterFile exposes a file on disk at /<token>/<name> and returns its full URL.
func (r *LANRelayServer) RegisterFile(name, contentType, diskPath string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	clean := strings.TrimPrefix(name, "/")
	r.files[clean] = relayFile{contentType: contentType, path: diskPath}
	return fmt.Sprintf("%s/%s/%s", r.baseURL, r.token, clean)
}

// RegisterUploadHook registers a PUT/POST handler at /<token>/<prefix> (exact or prefix match).
func (r *LANRelayServer) RegisterUploadHook(prefix string, fn func(w http.ResponseWriter, r *http.Request)) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	clean := strings.TrimPrefix(prefix, "/")
	r.putHooks[clean] = fn
	return fmt.Sprintf("%s/%s/%s", r.baseURL, r.token, clean)
}

// Close shuts down the ephemeral LAN HTTP server cleanly (idempotent).
func (r *LANRelayServer) Close() error {
	var closeErr error
	r.closeOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		closeErr = r.srv.Shutdown(ctx)
	})
	return closeErr
}

func (r *LANRelayServer) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	prefix := "/" + r.token + "/"
	if !strings.HasPrefix(req.URL.Path, prefix) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	sub := strings.TrimPrefix(req.URL.Path, prefix)

	switch req.Method {
	case http.MethodGet, http.MethodHead:
		r.mu.RLock()
		rf, ok := r.files[sub]
		r.mu.RUnlock()
		if !ok {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		if rf.contentType != "" {
			w.Header().Set("Content-Type", rf.contentType)
		}
		if rf.path != "" {
			http.ServeFile(w, req, rf.path)
			return
		}
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(rf.data)))
		w.WriteHeader(http.StatusOK)
		if req.Method == http.MethodGet {
			_, _ = w.Write(rf.data)
		}

	case http.MethodPut, http.MethodPost:
		r.mu.RLock()
		var handler func(http.ResponseWriter, *http.Request)
		if h, ok := r.putHooks[sub]; ok {
			handler = h
		} else {
			for p, h := range r.putHooks {
				if strings.HasSuffix(p, "/") && strings.HasPrefix(sub, p) {
					handler = h
					break
				}
			}
		}
		r.mu.RUnlock()
		if handler == nil {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		handler(w, req)

	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}
