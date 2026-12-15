package images

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/synistr/zte-mf289f-openwrt/flasher/internal/fit"
	"github.com/synistr/zte-mf289f-openwrt/flasher/internal/testdata"
	"github.com/synistr/zte-mf289f-openwrt/flasher/internal/tuning"
)

func buildValidTestFIT(kernelDesc, hashAlgo string) []byte {
	return testdata.BuildFIT("zte_mf289f", "zte,mf289f", "ZTE MF289F", kernelDesc, hashAlgo, false)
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

func TestMF286DImageSelectionAndPackages(t *testing.T) {
	initName, err := InitramfsFilenameForDevice("25.12.6", "mf286d")
	if err != nil || initName != "openwrt-25.12.6-ipq40xx-generic-zte_mf286d-initramfs-zImage.itb" {
		t.Fatalf("unexpected MF286D initramfs name: %q, %v", initName, err)
	}
	sysName, err := SysupgradeFilenameForDevice("24.10.8", "mf286d")
	if err != nil || sysName != "openwrt-24.10.8-ipq40xx-generic-zte_mf286d-squashfs-sysupgrade.bin" {
		t.Fatalf("unexpected MF286D sysupgrade name: %q, %v", sysName, err)
	}
	pkgs := ManualPackagesForDevice("24.10.8", "mf286d")
	if slices.Contains(pkgs, "ath10k-firmware-qca9984-ct") || !slices.Contains(pkgs, "kmod-usb-net-qmi-wwan") {
		t.Fatalf("unexpected MF286D 24.10 packages: %v", pkgs)
	}
	cfg := DefaultsForDevice(WifiDefaultsConfig{}, "mf286d")
	if cfg.Hostname != "MF286D-OpenWrt" || cfg.MultiCoreTuningEnabled() {
		t.Fatalf("unexpected MF286D defaults: %+v", cfg)
	}
}

func TestModernManualPackageDisplayContainsOnlyAdditions(t *testing.T) {
	pkgs := ManualPackagesForDevice("25.12.6", "mf289f")
	if !slices.Contains(pkgs, "luci") || slices.Contains(pkgs, "base-files") {
		t.Fatalf("expected only curated additions for 25.12, got %v", pkgs)
	}
}

func TestASUSelectionInstalledAllowsOnlyKnown24Aliases(t *testing.T) {
	installed := map[string]bool{
		"libgcc1":                    true,
		"libustream-mbedtls20201210": true,
		"nftables-json":              true,
	}
	for _, selection := range []string{"libgcc", "libustream-mbedtls", "nftables"} {
		if !asuSelectionInstalled(installed, selection) {
			t.Fatalf("expected known ImageBuilder alias %q to resolve", selection)
		}
	}
	if asuSelectionInstalled(installed, "dropbear") || asuSelectionInstalled(installed, "libustream-openssl") {
		t.Fatal("unexpected fuzzy package alias acceptance")
	}
}

func TestASURejectsPackageRemovalTokens(t *testing.T) {
	profiles := `{"default_packages":["base-files"],"profiles":{"zte_mf289f":{"device_packages":["uqmi"]}}}`
	profilesSHA := sha256.Sum256([]byte(profiles))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/profiles.json" {
			_, _ = io.WriteString(w, profiles)
			return
		}
		if r.URL.Path == "/sha256sums" {
			_, _ = fmt.Fprintf(w, "%x *profiles.json\n", profilesSHA)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	client := &Client{ASUBaseURL: "http://127.0.0.1:1", ReleaseBaseURL: srv.URL, HTTPClient: srv.Client()}
	for _, pkg := range []string{"-dropbear", "+base-files"} {
		_, err := client.BuildCustomSysupgradeASUForDeviceVersion(
			t.Context(), "25.12.6", "mf289f", t.TempDir(),
			WifiDefaultsConfig{WPA2Key: "VeryStrongPassphrase25126!"},
			[]string{pkg}, nil, nil,
		)
		if err == nil || !strings.Contains(err.Error(), "invalid extra package name") {
			t.Fatalf("expected %q to be rejected before submission, got %v", pkg, err)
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
	if !strings.Contains(script, tuning.InstallPacketSteering) || !strings.Contains(script, "mf289f-tune-irq.sh") || !strings.Contains(script, "flow_offloading='1'") {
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
	if strings.Contains(scriptNoTune, "mf289f-tune-irq.sh") || strings.Contains(scriptNoTune, "packet-steering.sh") {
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
	wifi := WifiDefaultsConfig{WPA2Key: "VeryStrongPassphrase25126!"}
	defaults, err := RenderFirstBootDefaults(DefaultsForDevice(wifi, "mf289f"))
	if err != nil {
		t.Fatal(err)
	}
	root := testdata.BuildASURootFS("zte_mf289f", AddedPackages(), DefaultOpenWrtVersion, defaults)
	sysTar := buildValidTestSysupgradeTar(kernel, root)
	sum := sha256.Sum256(sysTar)
	wantSHA := hex.EncodeToString(sum[:])

	const reqHash = "abc123def4567890"
	const imgName = "openwrt-25.12.6-custom-ipq40xx-generic-zte_mf289f-squashfs-sysupgrade.bin"
	profiles := `{"default_packages":["base-files","dropbear","netifd"],"profiles":{"zte_mf289f":{"device_packages":["uqmi","ath10k-firmware-qca9984-ct"]}}}`
	profilesSHA := sha256.Sum256([]byte(profiles))

	var polls atomic.Int32
	var invalidManifestSHA atomic.Bool
	var badBinDir atomic.Bool
	var badImgName atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/profiles.json":
			_, _ = io.WriteString(w, profiles)
		case r.Method == http.MethodGet && r.URL.Path == "/sha256sums":
			_, _ = fmt.Fprintf(w, "%x *profiles.json\n", profilesSHA)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/build":
			var req asuBuildRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if req.Version != DefaultOpenWrtVersion || req.Profile != TargetProfile || req.DiffPackages ||
				slices.Contains(req.Packages, "base-files") || slices.Contains(req.Packages, "uqmi") || !slices.Contains(req.Packages, "luci") {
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
			manifestSHA := wantSHA
			if invalidManifestSHA.Load() {
				manifestSHA = ""
			}
			binDir := reqHash
			if badBinDir.Load() {
				binDir = reqHash + "?poison=1"
			}
			outName := imgName
			if badImgName.Load() {
				outName = "evil#frag.bin"
			}
			_ = json.NewEncoder(w).Encode(asuBuildResponse{
				RequestHash:        reqHash,
				BinDir:             binDir,
				ImageBuilderStatus: "done",
				Detail:             "done",
				VersionNumber:      DefaultOpenWrtVersion,
				Target:             TargetPlatform,
				Images: []asuImageEntry{{
					Filesystem: "squashfs",
					Type:       "sysupgrade",
					Name:       outName,
					SHA256:     manifestSHA,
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
		HTTPClient:     srv.Client(),
		ReleaseBaseURL: srv.URL,
		ASUBaseURL:     srv.URL,
		PollInterval:   10 * time.Millisecond,
	}
	rep, err := client.BuildCustomSysupgradeASU(
		context.Background(),
		t.TempDir(),
		wifi,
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
	if !slices.Contains(rep.RootfsVerifiedFiles, "etc/uci-defaults/99-asu-defaults") {
		t.Fatal("first-boot defaults not verified")
	}
	// The same ASU artifact and manifest are invalid for another request.
	other := wifi
	other.WPA2Key = strings.Repeat("X", len(wifi.WPA2Key))
	dir := t.TempDir()
	if _, err := client.BuildCustomSysupgradeASU(t.Context(), dir, other, nil, nil, nil); err == nil ||
		!strings.Contains(err.Error(), "first-boot defaults") ||
		strings.Contains(err.Error(), other.WPA2Key) || strings.Contains(err.Error(), wifi.WPA2Key) {
		t.Fatal("stale defaults were accepted or private contents were exposed")
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatal("unverified download retained after rejecting defaults")
	}
	invalidManifestSHA.Store(true)
	if _, err := client.BuildCustomSysupgradeASU(
		context.Background(), t.TempDir(), wifi, nil, nil, nil,
	); err == nil || !strings.Contains(err.Error(), "invalid SHA-256") {
		t.Fatalf("expected missing ASU image checksum to fail closed, got %v", err)
	}
	invalidManifestSHA.Store(false)
	badBinDir.Store(true)
	if _, err := client.BuildCustomSysupgradeASU(
		context.Background(), t.TempDir(), wifi, nil, nil, nil,
	); err == nil || !strings.Contains(err.Error(), "unsafe bin_dir") {
		t.Fatalf("expected unsafe bin_dir rejection, got %v", err)
	}
	badBinDir.Store(false)
	badImgName.Store(true)
	if _, err := client.BuildCustomSysupgradeASU(
		context.Background(), t.TempDir(), wifi, nil, nil, nil,
	); err == nil || !strings.Contains(err.Error(), "unsafe image filename") {
		t.Fatalf("expected unsafe image filename rejection, got %v", err)
	}
}

func TestRealASUCustomBuildIfEnabled(t *testing.T) {
	if os.Getenv("MF289F_RUN_ASU_INTEGRATION") != "1" {
		t.Skip("set MF289F_RUN_ASU_INTEGRATION=1 to build and audit a real image")
	}
	version := os.Getenv("MF289F_ASU_VERSION")
	if version == "" {
		version = "25.12.6"
	}
	client := NewClient()
	rep, err := client.BuildCustomSysupgradeASUForDeviceVersion(
		t.Context(), version, "mf289f", t.TempDir(),
		WifiDefaultsConfig{WPA2Key: "Integration-Test-Only-25126!"}, nil, nil, func(message string) { t.Log(message) },
	)
	if err != nil {
		t.Fatal(err)
	}
	expectedManager := "apk"
	if strings.HasPrefix(version, "24.10.") {
		expectedManager = "opkg"
	}
	if rep.RootfsPackageManager != expectedManager || rep.RootfsPackageCount < 40 || rep.FIT.VerifiedHashNodes == 0 {
		t.Fatalf("real ASU artifact did not pass complete package/hash audit: %+v", rep)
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

func TestBuildMatchesSquashFSReleaseAndDefaults(t *testing.T) {
	kernel := buildValidTestFIT("ARM OpenWrt Linux-6.12.112", "sha1")
	for _, tc := range []struct{ name, release, actual, wantErr string }{
		{"missing", "25.12.6", "", "first-boot defaults"},
		{"wrong_release", "24.10.8", "requested\n", "expected \"25.12.6\""},
		{"same_length", "25.12.6", "different\n", "first-boot defaults"},
		{"exact", "25.12.6", "requested\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := testdata.BuildASURootFS("zte_mf289f", AddedPackages(), tc.release, tc.actual)
			path := filepath.Join(t.TempDir(), "custom.bin")
			if err := os.WriteFile(path, buildValidTestSysupgradeTar(kernel, root), 0600); err != nil {
				t.Fatal(err)
			}
			_, err := fit.VerifySysupgradeForBuild(path, "mf289f", "25.12.6", "requested\n")
			if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("expected %q, got %v", tc.wantErr, err)
			}
		})
	}
}
