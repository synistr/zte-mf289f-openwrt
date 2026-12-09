package images

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/synistr/zte-mf289f-openwrt/flasher/internal/fit"
)

func buildValidTestFIT(kernelDesc, hashAlgo string) []byte {
	const (
		fdtBeginNode = uint32(1)
		fdtEndNode   = uint32(2)
		fdtProp      = uint32(3)
		fdtEnd       = uint32(9)
	)
	var strBuf bytes.Buffer
	strOff := func(s string) uint32 {
		off := uint32(strBuf.Len())
		strBuf.WriteString(s)
		strBuf.WriteByte(0)
		return off
	}
	var st bytes.Buffer
	writeU32 := func(v uint32) { _ = binary.Write(&st, binary.BigEndian, v) }
	pad4 := func() {
		for st.Len()%4 != 0 {
			st.WriteByte(0)
		}
	}
	begin := func(name string) {
		writeU32(fdtBeginNode)
		st.WriteString(name)
		st.WriteByte(0)
		pad4()
	}
	end := func() { writeU32(fdtEndNode) }
	propStr := func(name, val string) {
		b := append([]byte(val), 0)
		writeU32(fdtProp)
		writeU32(uint32(len(b)))
		writeU32(strOff(name))
		st.Write(b)
		pad4()
	}
	propU32 := func(name string, val uint32) {
		writeU32(fdtProp)
		writeU32(4)
		writeU32(strOff(name))
		writeU32(val)
	}

	begin("")
	begin("images")
	begin("kernel-1")
	propStr("description", kernelDesc)
	propStr("type", "kernel")
	propU32("load", uint32(fit.ExpectedLoadEntry))
	propU32("entry", uint32(fit.ExpectedLoadEntry))
	begin("hash-1")
	propStr("algo", hashAlgo)
	end()
	end()
	end()
	begin("configurations")
	propStr("default", fit.ExpectedDefaultConfig)
	begin(fit.ExpectedDefaultConfig)
	propStr("kernel", "kernel-1")
	end()
	end()
	end()
	writeU32(fdtEnd)

	offStruct := uint32(40)
	sizeStruct := uint32(st.Len())
	offStrings := offStruct + sizeStruct
	sizeStrings := uint32(strBuf.Len())
	totalSize := offStrings + sizeStrings

	var hdr bytes.Buffer
	for _, v := range []uint32{
		fit.FDTHeaderMagic, totalSize, offStruct, offStrings, 40, 17, 16, 0, sizeStrings, sizeStruct,
	} {
		_ = binary.Write(&hdr, binary.BigEndian, v)
	}
	hdr.Write(st.Bytes())
	hdr.Write(strBuf.Bytes())
	return hdr.Bytes()
}

func buildValidTestSysupgradeTar(kernel, root []byte) []byte {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	add := func(name string, data []byte) {
		_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0644, Size: int64(len(data))})
		_, _ = tw.Write(data)
	}
	add("sysupgrade-zte_mf289f/CONTROL", []byte("BOARD=zte_mf289f\n"))
	add("sysupgrade-zte_mf289f/kernel", kernel)
	add("sysupgrade-zte_mf289f/root", root)
	_ = tw.Close()
	return buf.Bytes()
}

func TestDefaultPackagesMatchTemplateFile(t *testing.T) {
	tplPath := filepath.Join("..", "..", "..", "templates", "openwrt-24.10.8-packages.txt")
	raw, err := os.ReadFile(tplPath)
	if err != nil {
		t.Skipf("template file not found at %s (standalone build): %v", tplPath, err)
	}
	var want []string
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		want = append(want, line)
	}
	got := DefaultPackages()
	if len(got) != len(want) {
		t.Fatalf("package count mismatch: DefaultPackages()=%d vs template=%d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("package[%d] mismatch: got %q, template has %q", i, got[i], want[i])
		}
	}
}

func TestAddedPackagesMatchTemplateFile(t *testing.T) {
	tplPath := filepath.Join("..", "..", "..", "templates", "openwrt-25.12-addon-packages.txt")
	raw, err := os.ReadFile(tplPath)
	if err != nil {
		t.Skipf("template file not found at %s (standalone build): %v", tplPath, err)
	}
	var want []string
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		want = append(want, line)
	}
	got := AddedPackages()
	if len(got) != len(want) {
		t.Fatalf("package count mismatch: AddedPackages()=%d vs template=%d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("package[%d] mismatch: got %q, template has %q", i, got[i], want[i])
		}
	}
}

func TestRenderFirstBootDefaultsSafety(t *testing.T) {
	// Placeholder password must be rejected
	if _, err := RenderFirstBootDefaults(WifiDefaultsConfig{WPA2Key: PlaceholderWPA2Key}); err == nil {
		t.Fatal("expected placeholder WPA2 key to be rejected")
	}

	// Short password rejected
	if _, err := RenderFirstBootDefaults(WifiDefaultsConfig{WPA2Key: "short"}); err == nil {
		t.Fatal("expected <8 char WPA2 key to be rejected")
	}

	// "OpenWrt" SSID rejected
	if _, err := RenderFirstBootDefaults(WifiDefaultsConfig{SSID2G: "OpenWrt", WPA2Key: "StrongPassphrase123!"}); err == nil {
		t.Fatal("expected OpenWrt sentinel SSID to be rejected")
	}

	// Special shell metacharacters in WPA2 key and SSID must be safely single-quoted & pass sh -n
	trickyKey := `My$Pass'With"Ticks` + "`id`" + `\end`
	script, err := RenderFirstBootDefaults(WifiDefaultsConfig{
		Hostname: "MF289F-Home",
		Country:  "de",
		SSID2G:   "Home$2G 'Safe'",
		SSID5G:   "Home-5G",
		WPA2Key:  trickyKey,
	})
	if err != nil {
		t.Fatalf("RenderFirstBootDefaults tricky key failed: %v", err)
	}
	if !strings.Contains(script, "WIFI_COUNTRY='DE'") {
		t.Fatalf("expected uppercase DE country in script")
	}
	if !strings.Contains(script, "mf289f-tune-irq.sh") || !strings.Contains(script, "flow_offloading='1'") {
		t.Fatalf("expected multi-core IRQ/RPS & flow_offloading fix enabled by default")
	}
	disable := false
	scriptNoTune, err := RenderFirstBootDefaults(WifiDefaultsConfig{
		WPA2Key:               "StrongPassphrase123!",
		EnableMultiCoreTuning: &disable,
	})
	if err != nil {
		t.Fatalf("RenderFirstBootDefaults without tuning failed: %v", err)
	}
	if strings.Contains(scriptNoTune, "mf289f-tune-irq.sh") {
		t.Fatalf("expected multi-core tuning omitted when EnableMultiCoreTuning=false")
	}
	if shPath, err := exec.LookPath("sh"); err == nil {
		cmd := exec.Command(shPath, "-n")
		cmd.Stdin = strings.NewReader(script)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("generated 99-asu-defaults.sh failed sh -n: %v\n%s", err, string(out))
		}
	}
}

func TestDownloadOfficialInitramfsAndChecksumVerification(t *testing.T) {
	goodITB := buildValidTestFIT("ARM OpenWrt Linux-6.6.144", "sha1")
	sum := sha256.Sum256(goodITB)
	wantSHA := hex.EncodeToString(sum[:])

	var serveBadSHA atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sha256sums":
			h := wantSHA
			if serveBadSHA.Load() {
				h = strings.Repeat("a", 64)
			}
			_, _ = fmt.Fprintf(w, "%s *%s\n", h, OfficialInitramfsFilename)
		case "/" + OfficialInitramfsFilename:
			_, _ = w.Write(goodITB)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := &Client{
		HTTPClient:     srv.Client(),
		ReleaseBaseURL: srv.URL,
	}

	// 1. Checksum mismatch must fail and leave no finalized file
	serveBadSHA.Store(true)
	dir1 := t.TempDir()
	if _, err := client.DownloadOfficialInitramfs(context.Background(), dir1, nil, nil); err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") {
		t.Fatalf("expected SHA-256 mismatch error, got: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir1, OfficialInitramfsFilename)); !os.IsNotExist(err) {
		t.Fatal("file should not exist after SHA-256 mismatch")
	}

	// 2. Valid checksum + valid FIT must succeed
	serveBadSHA.Store(false)
	dir2 := t.TempDir()
	rep, err := client.DownloadOfficialInitramfs(context.Background(), dir2, nil, nil)
	if err != nil {
		t.Fatalf("DownloadOfficialInitramfs failed: %v", err)
	}
	if rep.SHA256 != wantSHA || rep.FIT.DefaultConfig != fit.ExpectedDefaultConfig {
		t.Fatalf("unexpected report: %+v", rep)
	}
}

func TestBuildCustomSysupgradeASU(t *testing.T) {
	kernel := buildValidTestFIT("ARM OpenWrt Linux-6.12.112", "sha1")
	root := append([]byte("hsqs"), make([]byte, 4096)...)
	sysTar := buildValidTestSysupgradeTar(kernel, root)
	sum := sha256.Sum256(sysTar)
	wantSHA := hex.EncodeToString(sum[:])

	const reqHash = "abc123def4567890"
	const imgName = "openwrt-25.12.6-custom-ipq40xx-generic-zte_mf289f-squashfs-sysupgrade.bin"

	var polls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/build":
			var req asuBuildRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if req.Version != DefaultOpenWrtVersion || req.Profile != TargetProfile || !req.DiffPackages {
				http.Error(w, "wrong target/version/diff_packages", http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(asuBuildResponse{
				RequestHash:        reqHash,
				ImageBuilderStatus: "queued",
				Detail:             "queued",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/build/"+reqHash:
			if polls.Add(1) == 1 {
				w.WriteHeader(http.StatusAccepted)
				_ = json.NewEncoder(w).Encode(asuBuildResponse{
					RequestHash:        reqHash,
					ImageBuilderStatus: "building_image",
					Detail:             "building",
				})
				return
			}
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(asuBuildResponse{
				RequestHash:        reqHash,
				BinDir:             reqHash,
				ImageBuilderStatus: "done",
				Detail:             "done",
				VersionNumber:      DefaultOpenWrtVersion,
				Target:             TargetPlatform,
				Images: []asuImageEntry{{
					Filesystem: "squashfs",
					Type:       "sysupgrade",
					Name:       imgName,
					SHA256:     wantSHA,
				}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/store/"+reqHash+"/"+imgName:
			_, _ = w.Write(sysTar)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := &Client{
		HTTPClient:   srv.Client(),
		ASUBaseURL:   srv.URL,
		PollInterval: 10 * time.Millisecond,
	}
	rep, err := client.BuildCustomSysupgradeASU(
		context.Background(),
		t.TempDir(),
		WifiDefaultsConfig{WPA2Key: "VeryStrongPassphrase25126!"},
		nil,
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("BuildCustomSysupgradeASU failed: %v", err)
	}
	if rep.SHA256 != wantSHA || rep.Board != "zte_mf289f" {
		t.Fatalf("unexpected ASU sysupgrade report: %+v", rep)
	}
}

func TestNewClientResolvesVersionSpecificReleaseURL(t *testing.T) {
	c := NewClient()
	if got, want := c.releaseBaseFor("24.10.8"), "https://downloads.openwrt.org/releases/24.10.8/targets/ipq40xx/generic"; got != want {
		t.Fatalf("releaseBaseFor(24.10.8) = %q, want %q", got, want)
	}
	if got, want := c.releaseBaseFor("25.12.6"), "https://downloads.openwrt.org/releases/25.12.6/targets/ipq40xx/generic"; got != want {
		t.Fatalf("releaseBaseFor(25.12.6) = %q, want %q", got, want)
	}
	override := &Client{ReleaseBaseURL: "http://127.0.0.1:9999/custom/"}
	if got, want := override.releaseBaseFor("24.10.8"), "http://127.0.0.1:9999/custom"; got != want {
		t.Fatalf("override releaseBaseFor = %q, want %q", got, want)
	}
}
