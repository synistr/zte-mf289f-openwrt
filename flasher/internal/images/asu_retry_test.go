package images

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/synistr/zte-openwrt-flasher/flasher/internal/device"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/testdata"
)

const sectionFailure = "Error: Impossible package selection: missing (openwrt:section)"

func TestASUSectionRetry(t *testing.T) {
	for _, p := range device.Profiles() {
		for _, tc := range []struct {
			name                            string
			firstFailure, secondFailure     string
			cached, wrongScript, genericTLS bool
			removePackage                   string
			wantPosts                       int32
			wantError                       string
		}{
			{name: "upstream fixed", genericTLS: true, wantPosts: 1},
			{name: "failed poll", firstFailure: sectionFailure, wantPosts: 2},
			{name: "cached failure on submit", firstFailure: sectionFailure, cached: true, wantPosts: 2},
			{name: "second failure", firstFailure: sectionFailure, secondFailure: sectionFailure, wantPosts: 2, wantError: "openwrt:section"},
			{name: "multiple failures", firstFailure: sectionFailure + " conflicts (another-package)", wantPosts: 1, wantError: "conflicts (another-package)"},
			{name: "marker in stderr only", firstFailure: "unrelated failure", wantPosts: 1, wantError: "failed"},
			{name: "bad image on first attempt", removePackage: "dropbear", wantPosts: 1, wantError: "dropbear"},
			{name: "missing ABI on retry", firstFailure: sectionFailure, genericTLS: true, wantPosts: 2, wantError: "libustream-mbedtls20201210"},
			{name: "missing profile package on retry", firstFailure: sectionFailure, removePackage: "profile-extra", wantPosts: 2, wantError: "profile-extra"},
			{name: "missing user package on retry", firstFailure: sectionFailure, removePackage: "user-extra", wantPosts: 2, wantError: "user-extra"},
			{name: "wrong defaults on retry", firstFailure: sectionFailure, wrongScript: true, wantPosts: 2, wantError: "first-boot defaults"},
		} {
			t.Run(p.ID+"/"+tc.name, func(t *testing.T) {
				const version = "25.12.6"
				wifi := WifiDefaultsConfig{WPA2Key: "Synthetic-Test-Only!"}
				defaults, err := RenderFirstBootDefaults(DefaultsForDevice(wifi, p.ID))
				if err != nil {
					t.Fatal(err)
				}
				profiles := fmt.Sprintf(`{"version_number":"25.12.6","target":"ipq40xx/generic","default_packages":["base-files","libustream-mbedtls"],"profiles":{%q:{"device_packages":["uqmi","profile-extra"]}}}`, p.OpenWrtProfile)
				requested := append(AddedPackages(), "user-extra")
				script := defaults
				if tc.wrongScript {
					script += "\necho other\n"
				}
				root := testdata.BuildTestRoot(p.OpenWrtProfile, append(slices.Clone(requested), "profile-extra"), version, script, "6.12.112", func(dir string) {
					pkg := func(name string) string { return filepath.Join(dir, "lib/apk/packages", name+".list") }
					var err error
					if tc.genericTLS {
						// A generic record passes the base audit. The retry needs the exact ABI.
						err = os.Rename(pkg("libustream-mbedtls20201210"), pkg("libustream-mbedtls"))
					} else if tc.removePackage != "" {
						err = os.Remove(pkg(tc.removePackage))
					}
					if err != nil {
						t.Fatal(err)
					}
				})
				kernel := testdata.BuildFIT(p.OpenWrtProfile, p.FITCompatible, p.Model, "ARM OpenWrt Linux-6.12.112", "sha1", false)
				image := testdata.BuildSysupgradeWithRoot(p.OpenWrtProfile, kernel, root)
				var posts atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					fail := func(hash, detail string) {
						w.WriteHeader(http.StatusInternalServerError)
						_ = json.NewEncoder(w).Encode(map[string]any{
							"request_hash": hash, "imagebuilder_status": "failed", "status": 500, "detail": detail,
							"request": map[string]string{"defaults": defaults}, "stderr": sectionFailure,
						})
					}
					switch r.URL.Path {
					case "/profiles.json":
						_, _ = io.WriteString(w, profiles)
					case "/sha256sums":
						_, _ = fmt.Fprintf(w, "%x *profiles.json\n", sha256.Sum256([]byte(profiles)))
					case "/api/v1/build":
						n := posts.Add(1)
						var req asuBuildRequest
						want := slices.Clone(requested)
						if n == 2 {
							want = append(want, "-libustream-mbedtls", "libustream-mbedtls20201210")
						}
						if n > tc.wantPosts || r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&req) != nil ||
							req.DiffPackages || req.Profile != p.OpenWrtProfile || req.Target != TargetPlatform || req.Version != version ||
							req.Defaults != defaults || !slices.Equal(req.Packages, want) {
							t.Error("unexpected ASU request or altered build inputs")
							http.Error(w, "bad request", 400)
							return
						}
						if n == 1 && tc.cached {
							fail("job1", tc.firstFailure)
							return
						}
						w.WriteHeader(http.StatusAccepted)
						_ = json.NewEncoder(w).Encode(asuBuildResponse{RequestHash: fmt.Sprintf("job%d", n), ImageBuilderStatus: "queued"})
					case "/api/v1/build/job1", "/api/v1/build/job2":
						job := filepath.Base(r.URL.Path)
						detail := tc.firstFailure
						if job == "job2" {
							detail = tc.secondFailure
						}
						if detail != "" {
							fail(job, detail)
							return
						}
						_ = json.NewEncoder(w).Encode(asuBuildResponse{
							RequestHash: job, ImageBuilderStatus: "done", VersionNumber: version, Target: TargetPlatform,
							Images: []asuImageEntry{{Filesystem: "squashfs", Type: "sysupgrade", Name: "test.bin", SHA256: fmt.Sprintf("%x", sha256.Sum256(image))}},
						})
					case "/store/job1/test.bin", "/store/job2/test.bin":
						_, _ = w.Write(image)
					default:
						http.NotFound(w, r)
					}
				}))
				defer srv.Close()
				c := &Client{HTTPClient: srv.Client(), ReleaseBaseURL: srv.URL, ASUBaseURL: srv.URL, PollInterval: time.Millisecond}
				dir := t.TempDir()
				var logs strings.Builder
				rep, err := c.BuildCustomSysupgradeASUForDeviceVersion(t.Context(), version, p.ID, dir, wifi, []string{"user-extra"}, nil, func(s string) { logs.WriteString(s) })
				if strings.Contains(logs.String()+fmt.Sprint(err), wifi.WPA2Key) {
					t.Fatal("ASU response exposed Wi-Fi key")
				}
				if posts.Load() != tc.wantPosts {
					t.Fatalf("got %d builds, want %d", posts.Load(), tc.wantPosts)
				}
				if tc.wantError == "" {
					if err != nil || rep == nil || rep.DeviceID != p.ID {
						t.Fatalf("valid build rejected: %v", err)
					}
					return
				}
				if rep != nil || err == nil || !strings.Contains(err.Error(), tc.wantError) {
					t.Fatalf("wanted rejection containing %q, got %v", tc.wantError, err)
				}
				if files, e := os.ReadDir(dir); e != nil || len(files) != 0 {
					t.Fatal("failed build left files in image directory")
				}
			})
		}
	}
}

func TestASUSectionRetryScope(t *testing.T) {
	req := asuBuildRequest{Version: "25.12.6", Profile: "zte_mf289f", Target: "ipq40xx/generic", Packages: AddedPackages()}
	required := []string{"libustream-mbedtls"}
	if req.canRetrySection(nil) || req.canRetrySection([]string{"libustream-mbedtls20201210"}) {
		t.Error("retry without manifest alias")
	}
	for _, v := range []string{"24.10.8", "25.12.5", "25.12.7", "25.12.6-rc1"} {
		other := req
		other.Version = v
		if other.canRetrySection(required) {
			t.Errorf("retry on untested release %s", v)
		}
	}
	req.Packages = append(req.Packages, "libustream-mbedtls")
	if req.canRetrySection(required) {
		t.Error("overrode a user-selected package")
	}
}
