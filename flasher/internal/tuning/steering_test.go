package tuning

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPlatformHook(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("requires sh")
	}
	root := t.TempDir()
	write := func(name, contents string) {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0755); err != nil {
			t.Fatal(err)
		}
	}
	read := func(name string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	write("etc/sysupgrade.conf", "/keep\n")
	write("usr/libexec/network/packet-steering.uc", "#!/bin/sh\necho stock \"$@\"\nexit \"${STATUS:-0}\"\n")
	write("usr/sbin/mf289f-tune-irq.sh", "#!/bin/sh\necho tune\n")
	write("bin/uci", "#!/bin/sh\necho \"$FLOWS\"\n")
	const hook = "usr/libexec/platform/packet-steering.sh"
	install := func() error {
		// Isolate all paths including the ones written into the hook itself.
		text := strings.NewReplacer("/usr/", root+"/usr/", "/etc/", root+"/etc/").Replace(InstallPacketSteering)
		cmd := exec.Command(sh, "-e")
		cmd.Stdin = strings.NewReader(text)
		return cmd.Run()
	}
	for i := 0; i < 2; i++ {
		if err := install(); err != nil {
			t.Fatal(err)
		}
	}
	if conf := read("etc/sysupgrade.conf"); conf != "/keep\n"+root+"/"+hook+"\n" {
		t.Fatalf("unexpected persistence: %q", conf)
	}
	for _, tc := range []struct{ mode, flows, status, want string }{
		{"2", "", "0", "stock 2\ntune\n"},
		{"2", "128", "0", "stock -l 128 2\ntune\n"},
		{"0", "0", "0", "stock 0\n"},
		{"2", "", "1", "stock 2\n"},
	} {
		cmd := exec.Command(filepath.Join(root, hook), tc.mode)
		cmd.Env = []string{"PATH=" + root + "/bin", "FLOWS=" + tc.flows, "STATUS=" + tc.status}
		out, err := cmd.CombinedOutput()
		if (err != nil) != (tc.status != "0") || string(out) != tc.want {
			t.Fatalf("mode %s flows %s: %q, %v", tc.mode, tc.flows, out, err)
		}
	}
	write(hook, "# custom hook\n")
	if install() == nil || read(hook) != "# custom hook\n" {
		t.Fatal("overwrote a custom hook")
	}
}
