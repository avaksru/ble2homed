package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func stage(t *testing.T) (root, scripts string) {
	t.Helper()
	dir := t.TempDir()
	root = filepath.Join(dir, "root")
	scripts = filepath.Join(dir, "scripts")
	files := map[string]string{
		"root/usr/bin/homed-ble":         "#!/bin/sh\necho bin\n",
		"root/etc/homed/homed-ble.conf":  "{}\n",
		"root/etc/init.d/homed-ble":      "#!/bin/sh /etc/rc.common\n",
		"root/usr/share/homed-web/a.txt": "odd",
		"scripts/postinst":               "#!/bin/sh\nexit 0\n",
		"scripts/prerm":                  "#!/bin/sh\nexit 0\n",
	}
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		mode := os.FileMode(0o644)
		if strings.Contains(name, "bin/") || strings.Contains(name, "init.d") {
			mode = 0o755
		}
		if err := os.WriteFile(p, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	return root, scripts
}

func pkg(t *testing.T, format string) Package {
	root, scripts := stage(t)
	return Package{
		Format: format, Name: "homed-ble", Version: "1.2.3+nightly20261209.1200.abcdef0",
		Arch: "x86_64", Description: "test package", Conffiles: []string{"/etc/homed/homed-ble.conf"},
		Root: root, ScriptsDir: scripts, ModTime: time.Unix(1700000000, 0),
	}
}

func checkMembers(t *testing.T, p Package, members map[string][]byte) {
	t.Helper()
	if string(members["debian-binary"]) != "2.0\n" {
		t.Fatalf("debian-binary = %q", members["debian-binary"])
	}
	names, bodies, modes, err := readTarGz(members["control.tar.gz"])
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"./", "./control", "./conffiles", "./postinst", "./prerm"}
	if p.Format == "deb" {
		want = []string{"./", "./control", "./conffiles", "./md5sums", "./postinst", "./prerm"}
	}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("control entries = %v, want %v", names, want)
	}
	if modes["./postinst"] != 0o755 {
		t.Errorf("postinst mode = %o", modes["./postinst"])
	}
	if got := string(bodies["./conffiles"]); got != "/etc/homed/homed-ble.conf\n" {
		t.Errorf("conffiles = %q", got)
	}
	control := string(bodies["./control"])
	for _, f := range []string{"Package: homed-ble\n", "Version: " + p.Version + "\n", "Architecture: x86_64\n", "Description: test package\n"} {
		if !strings.Contains(control, f) {
			t.Errorf("control lacks %q:\n%s", f, control)
		}
	}
	size := "Installed-Size: 50\n" // bytes for ipk
	if p.Format == "deb" {
		size = "Installed-Size: 1\n" // KiB for deb
		if !strings.Contains(string(bodies["./md5sums"]), "  usr/bin/homed-ble\n") {
			t.Errorf("md5sums = %q", bodies["./md5sums"])
		}
	}
	if !strings.Contains(control, size) {
		t.Errorf("control lacks %q:\n%s", size, control)
	}

	names, bodies, modes, err = readTarGz(members["data.tar.gz"])
	if err != nil {
		t.Fatal(err)
	}
	wantData := []string{"./", "./etc/", "./etc/homed/", "./etc/homed/homed-ble.conf", "./etc/init.d/",
		"./etc/init.d/homed-ble", "./usr/", "./usr/bin/", "./usr/bin/homed-ble", "./usr/share/",
		"./usr/share/homed-web/", "./usr/share/homed-web/a.txt"}
	if !reflect.DeepEqual(names, wantData) {
		t.Fatalf("data entries = %v, want %v", names, wantData)
	}
	if modes["./usr/bin/homed-ble"] != 0o755 || modes["./etc/init.d/homed-ble"] != 0o755 || modes["./etc/homed/homed-ble.conf"] != 0o644 {
		t.Errorf("modes = %v", modes)
	}
	if string(bodies["./usr/share/homed-web/a.txt"]) != "odd" {
		t.Errorf("a.txt = %q", bodies["./usr/share/homed-web/a.txt"])
	}
}

func TestIPK(t *testing.T) {
	p := pkg(t, "ipk")
	out, err := Build(p)
	if err != nil {
		t.Fatal(err)
	}
	names, bodies, _, err := readTarGz(out)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"./debian-binary", "./control.tar.gz", "./data.tar.gz"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("ipk members = %v, want %v", names, want)
	}
	checkMembers(t, p, map[string][]byte{
		"debian-binary":  bodies["./debian-binary"],
		"control.tar.gz": bodies["./control.tar.gz"],
		"data.tar.gz":    bodies["./data.tar.gz"],
	})

	again, err := Build(p)
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != string(out) {
		t.Error("build is not reproducible")
	}
}

func TestDEB(t *testing.T) {
	p := pkg(t, "deb")
	out, err := Build(p)
	if err != nil {
		t.Fatal(err)
	}
	ms, err := readAr(out)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	m := map[string][]byte{}
	for _, x := range ms {
		names = append(names, x.name)
		m[x.name] = x.data
	}
	if want := []string{"debian-binary", "control.tar.gz", "data.tar.gz"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("deb members = %v, want %v", names, want)
	}
	checkMembers(t, p, m)
}

func TestValidate(t *testing.T) {
	for name, mod := range map[string]func(*Package){
		"format":   func(p *Package) { p.Format = "rpm" },
		"version":  func(p *Package) { p.Version = "nightly" },
		"space":    func(p *Package) { p.Version = "1 2" },
		"conffile": func(p *Package) { p.Conffiles = []string{"/etc/missing"} },
		"relative": func(p *Package) { p.Conffiles = []string{"etc/homed/homed-ble.conf"} },
		"name":     func(p *Package) { p.Name = "" },
	} {
		p := pkg(t, "ipk")
		mod(&p)
		if _, err := Build(p); err == nil {
			t.Errorf("%s: Build succeeded, want error", name)
		}
	}
}
