// Command mkpkg builds OpenWrt .ipk and Debian .deb packages from a staged
// root directory without the OpenWrt SDK or dpkg.
//
// Both formats hold the same three members: "debian-binary" ("2.0\n"),
// "control.tar.gz" (control file, conffiles, maintainer scripts) and
// "data.tar.gz" (the installed files). A .deb is an ar archive of them, an
// .ipk a gzip-compressed tar archive (as produced by OpenWrt's ipkg-build).
// All entries are owned by root:root and get a fixed modification time, so the
// output is reproducible for the same input.
//
//	mkpkg -format ipk -root stage -name homed-ble -version 1.0 -arch x86_64 \
//	      -scripts packaging/openwrt -conffiles /etc/homed/homed-ble.conf \
//	      -description "..." -out homed-ble_1.0_x86_64.ipk
package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/md5"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Package describes the package to build.
type Package struct {
	Format      string // "ipk" or "deb"
	Name        string
	Version     string
	Arch        string
	Maintainer  string
	Description string
	Homepage    string
	Depends     string
	Section     string
	Conffiles   []string // absolute paths inside the package
	Private     []string // absolute paths packed with mode 0600
	Root        string   // staged file tree
	ScriptsDir  string   // optional: postinst, prerm, postrm, preinst
	ModTime     time.Time
}

var scriptNames = []string{"preinst", "postinst", "prerm", "postrm"}

func main() {
	var p Package
	var conffiles, private, out string
	var epoch int64
	flag.StringVar(&p.Format, "format", "ipk", "package format: ipk or deb")
	flag.StringVar(&p.Name, "name", "", "package name")
	flag.StringVar(&p.Version, "version", "", "package version")
	flag.StringVar(&p.Arch, "arch", "", "package architecture (opkg or dpkg name)")
	flag.StringVar(&p.Maintainer, "maintainer", "ble2homed contributors", "Maintainer field")
	flag.StringVar(&p.Description, "description", "", "one-line description")
	flag.StringVar(&p.Homepage, "homepage", "", "Homepage field (optional)")
	flag.StringVar(&p.Depends, "depends", "", "Depends field (optional)")
	flag.StringVar(&p.Section, "section", "net", "Section field")
	flag.StringVar(&private, "private", "", "comma-separated files packed with mode 0600 (absolute paths)")
	flag.StringVar(&conffiles, "conffiles", "", "comma-separated conffiles (absolute paths)")
	flag.StringVar(&p.Root, "root", "", "staged root directory")
	flag.StringVar(&p.ScriptsDir, "scripts", "", "directory with maintainer scripts (optional)")
	flag.StringVar(&out, "out", "", "output file")
	flag.Int64Var(&epoch, "mtime", envEpoch(), "modification time of all entries (Unix seconds; default $SOURCE_DATE_EPOCH or 0)")
	flag.Parse()

	if conffiles != "" {
		p.Conffiles = strings.Split(conffiles, ",")
	}
	if private != "" {
		p.Private = strings.Split(private, ",")
	}
	p.ModTime = time.Unix(epoch, 0)
	if out == "" {
		fail(errors.New("-out is required"))
	}
	data, err := Build(p)
	if err != nil {
		fail(err)
	}
	if err := os.WriteFile(out, data, 0o644); err != nil {
		fail(err)
	}
}

func envEpoch() int64 {
	v, err := strconv.ParseInt(os.Getenv("SOURCE_DATE_EPOCH"), 10, 64)
	if err != nil {
		return 0
	}
	return v
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "mkpkg:", err)
	os.Exit(1)
}

// Build returns the package file contents.
func Build(p Package) ([]byte, error) {
	if err := p.validate(); err != nil {
		return nil, err
	}
	data, size, sums, err := p.dataTar()
	if err != nil {
		return nil, err
	}
	control, err := p.controlTar(size, sums)
	if err != nil {
		return nil, err
	}
	members := []member{
		{"debian-binary", []byte("2.0\n")},
		{"control.tar.gz", control},
		{"data.tar.gz", data},
	}
	if p.Format == "deb" {
		return arArchive(members, p.ModTime), nil
	}
	return outerTarGz(members, p.ModTime)
}

func (p Package) validate() error {
	if p.Format != "ipk" && p.Format != "deb" {
		return fmt.Errorf("unknown format %q (want ipk or deb)", p.Format)
	}
	for name, v := range map[string]string{"-name": p.Name, "-version": p.Version, "-arch": p.Arch, "-root": p.Root, "-description": p.Description} {
		if v == "" {
			return fmt.Errorf("%s is required", name)
		}
		if strings.ContainsAny(v, "\n") {
			return fmt.Errorf("%s must be a single line", name)
		}
	}
	if strings.ContainsAny(p.Version, " _/") || !strings.ContainsAny(p.Version[:1], "0123456789") {
		return fmt.Errorf("version %q must start with a digit and contain no spaces, '_' or '/'", p.Version)
	}
	for _, c := range p.Conffiles {
		if !strings.HasPrefix(c, "/") {
			return fmt.Errorf("conffile %q must be an absolute path", c)
		}
		if _, err := os.Stat(filepath.Join(p.Root, filepath.FromSlash(c))); err != nil {
			return fmt.Errorf("conffile %q is not in the root: %w", c, err)
		}
	}
	return nil
}

type member struct {
	name string
	data []byte
}

type tarWriter struct {
	buf bytes.Buffer
	gz  *gzip.Writer
	tw  *tar.Writer
	mt  time.Time
}

func newTarWriter(mt time.Time) *tarWriter {
	t := &tarWriter{mt: mt}
	t.gz, _ = gzip.NewWriterLevel(&t.buf, gzip.BestCompression)
	t.gz.ModTime = mt
	t.tw = tar.NewWriter(t.gz)
	return t
}

func (t *tarWriter) header(name string, mode int64, typ byte, size int64) error {
	return t.tw.WriteHeader(&tar.Header{
		Name: name, Mode: mode, Typeflag: typ, Size: size,
		Uname: "root", Gname: "root", ModTime: t.mt, Format: tar.FormatGNU,
	})
}

func (t *tarWriter) file(name string, mode int64, data []byte) error {
	if err := t.header(name, mode, tar.TypeReg, int64(len(data))); err != nil {
		return err
	}
	_, err := t.tw.Write(data)
	return err
}

func (t *tarWriter) close() ([]byte, error) {
	if err := t.tw.Close(); err != nil {
		return nil, err
	}
	if err := t.gz.Close(); err != nil {
		return nil, err
	}
	return t.buf.Bytes(), nil
}

// isPrivate reports whether path (absolute) must be packed with mode 0600.
func (p Package) isPrivate(path string) bool {
	for _, f := range p.Private {
		if f == path {
			return true
		}
	}
	return false
}

// dataTar packs the root tree. It returns the archive, the installed size in
// bytes and the md5sums file contents (used by .deb).
func (p Package) dataTar() ([]byte, int64, []byte, error) {
	var paths []string
	err := filepath.WalkDir(p.Root, func(fp string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(p.Root, fp)
		if err != nil {
			return err
		}
		if rel != "." {
			paths = append(paths, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		return nil, 0, nil, err
	}
	sort.Strings(paths)

	t := newTarWriter(p.ModTime)
	var size int64
	var sums bytes.Buffer
	if err := t.header("./", 0o755, tar.TypeDir, 0); err != nil {
		return nil, 0, nil, err
	}
	for _, rel := range paths {
		fp := filepath.Join(p.Root, filepath.FromSlash(rel))
		fi, err := os.Lstat(fp)
		if err != nil {
			return nil, 0, nil, err
		}
		name := "./" + rel
		switch {
		case fi.IsDir():
			err = t.header(name+"/", 0o755, tar.TypeDir, 0)
		case fi.Mode().IsRegular():
			var b []byte
			if b, err = os.ReadFile(fp); err != nil {
				return nil, 0, nil, err
			}
			mode := int64(0o644)
			if fi.Mode()&0o111 != 0 {
				mode = 0o755
			} else if p.isPrivate("/" + strings.TrimPrefix(rel, "./")) {
				mode = 0o600 // e.g. the config with the MQTT password
			}
			size += int64(len(b))
			fmt.Fprintf(&sums, "%x  %s\n", md5.Sum(b), rel)
			err = t.file(name, mode, b)
		default:
			err = fmt.Errorf("%s: unsupported file type %v", rel, fi.Mode().Type())
		}
		if err != nil {
			return nil, 0, nil, err
		}
	}
	b, err := t.close()
	return b, size, sums.Bytes(), err
}

// Control returns the control file text.
func (p Package) Control(installedSize int64) string {
	var b strings.Builder
	field := func(k, v string) {
		if v != "" {
			fmt.Fprintf(&b, "%s: %s\n", k, v)
		}
	}
	field("Package", p.Name)
	field("Version", p.Version)
	field("Depends", p.Depends)
	field("Section", p.Section)
	field("Architecture", p.Arch)
	if p.Format == "deb" {
		field("Priority", "optional")
		field("Installed-Size", strconv.FormatInt((installedSize+1023)/1024, 10)) // KiB
	} else {
		field("Priority", "standard")                                 // as the other HOMEd packages
		field("Installed-Size", strconv.FormatInt(installedSize, 10)) // bytes, as ipkg-build
	}
	field("Maintainer", p.Maintainer)
	field("Homepage", p.Homepage)
	field("Description", p.Description)
	return b.String()
}

func (p Package) controlTar(installedSize int64, md5sums []byte) ([]byte, error) {
	t := newTarWriter(p.ModTime)
	if err := t.header("./", 0o755, tar.TypeDir, 0); err != nil {
		return nil, err
	}
	if err := t.file("./control", 0o644, []byte(p.Control(installedSize))); err != nil {
		return nil, err
	}
	if len(p.Conffiles) > 0 {
		if err := t.file("./conffiles", 0o644, []byte(strings.Join(p.Conffiles, "\n")+"\n")); err != nil {
			return nil, err
		}
	}
	if p.Format == "deb" {
		if err := t.file("./md5sums", 0o644, md5sums); err != nil {
			return nil, err
		}
	}
	if p.ScriptsDir != "" {
		for _, s := range scriptNames {
			b, err := os.ReadFile(filepath.Join(p.ScriptsDir, s))
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if err := t.file("./"+s, 0o755, b); err != nil {
				return nil, err
			}
		}
	}
	return t.close()
}

func outerTarGz(members []member, mt time.Time) ([]byte, error) {
	t := newTarWriter(mt)
	for _, m := range members {
		if err := t.file("./"+m.name, 0o644, m.data); err != nil {
			return nil, err
		}
	}
	return t.close()
}

// arArchive writes a System V ar archive as used by .deb files.
func arArchive(members []member, mt time.Time) []byte {
	var b bytes.Buffer
	b.WriteString("!<arch>\n")
	for _, m := range members {
		fmt.Fprintf(&b, "%-16s%-12d%-6d%-6d%-8s%-10d`\n", m.name, mt.Unix(), 0, 0, "100644", len(m.data))
		b.Write(m.data)
		if len(m.data)%2 == 1 {
			b.WriteByte('\n')
		}
	}
	return b.Bytes()
}

// readAr parses an ar archive (used by the tests).
func readAr(data []byte) ([]member, error) {
	if !bytes.HasPrefix(data, []byte("!<arch>\n")) {
		return nil, errors.New("not an ar archive")
	}
	data = data[8:]
	var ms []member
	for len(data) > 0 {
		if len(data) < 60 {
			return nil, errors.New("truncated ar header")
		}
		h := data[:60]
		size, err := strconv.Atoi(strings.TrimSpace(string(h[48:58])))
		if err != nil || string(h[58:60]) != "`\n" || 60+size > len(data) {
			return nil, errors.New("bad ar header")
		}
		ms = append(ms, member{strings.TrimRight(string(h[:16]), " /"), data[60 : 60+size]})
		data = data[60+size:]
		if size%2 == 1 && len(data) > 0 {
			data = data[1:]
		}
	}
	return ms, nil
}

// readTarGz returns the entries of a gzip-compressed tar archive in order;
// directories have a nil body.
func readTarGz(data []byte) ([]string, map[string][]byte, map[string]int64, error) {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, nil, nil, err
	}
	tr := tar.NewReader(gz)
	var names []string
	bodies := map[string][]byte{}
	modes := map[string]int64{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return names, bodies, modes, nil
		}
		if err != nil {
			return nil, nil, nil, err
		}
		if h.Uid != 0 || h.Gid != 0 {
			return nil, nil, nil, fmt.Errorf("%s: owner %d:%d, want 0:0", h.Name, h.Uid, h.Gid)
		}
		names = append(names, h.Name)
		modes[h.Name] = h.Mode
		if h.Typeflag == tar.TypeReg {
			b, err := io.ReadAll(tr)
			if err != nil {
				return nil, nil, nil, err
			}
			bodies[h.Name] = b
		}
	}
}
