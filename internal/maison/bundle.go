package maison

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	formatVersion = 1
	manifestName  = "maison.json"
	maxFile       = 10 << 20
	maxTotal      = 512 << 20
)

type fileInfo struct {
	Mode string `json:"mode"`
}

type repository struct {
	Commit string `json:"commit"`
	URL    string `json:"url"`
}

type manifest struct {
	AUR        []string              `json:"aur"`
	Extensions []string              `json:"extensions"`
	Files      map[string]fileInfo   `json:"files"`
	Format     int                   `json:"format"`
	GSettings  map[string]string     `json:"gsettings"`
	Hardware   hardware              `json:"hardware"`
	Home       string                `json:"home"`
	Links      map[string]string     `json:"links"`
	Omarchy    string                `json:"omarchy"`
	Packages   []string              `json:"packages"`
	Repos      map[string]repository `json:"repos"`
	Theme      string                `json:"theme"`
}

// bundle is a saved setup: a manifest, and the contents of each file by path.
type bundle struct {
	manifest manifest
	contents map[string][]byte
}

var (
	packageName   = regexp.MustCompile(`^[A-Za-z0-9@_+][A-Za-z0-9@._+-]*$`)
	extensionName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*\.[A-Za-z0-9][A-Za-z0-9._-]*$`)
	repoURL       = regexp.MustCompile(`^(https://|ssh://[A-Za-z0-9]|git@[A-Za-z0-9.-]+:)\S+$`)
	commitID      = regexp.MustCompile(`^[0-9a-f]{40,64}$`)
)

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func (b *bundle) manifestJSON() ([]byte, error) {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	err := encoder.Encode(b.manifest)
	return out.Bytes(), err
}

// replaceFile writes a file in one step, so a failure leaves the old one whole.
func replaceFile(path string, mode fs.FileMode, write func(io.Writer) error) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), ".maison-*")
	if err != nil {
		return err
	}
	defer os.Remove(temporary.Name())
	err = write(temporary)
	err = errors.Join(err, temporary.Chmod(mode), temporary.Close())
	if err != nil {
		return err
	}
	return os.Rename(temporary.Name(), path)
}

func writeBytes(path string, data []byte, mode fs.FileMode) error {
	return replaceFile(path, mode, func(w io.Writer) error {
		_, err := w.Write(data)
		return err
	})
}

func (b *bundle) writeFile(path string) error {
	description, err := b.manifestJSON()
	if err != nil {
		return err
	}
	return replaceFile(path, 0o600, func(w io.Writer) error {
		zipped := gzip.NewWriter(w)
		archive := tar.NewWriter(zipped)
		add := func(name string, data []byte) error {
			header := &tar.Header{Name: name, Size: int64(len(data)), Mode: 0o600, ModTime: time.Now(), Typeflag: tar.TypeReg}
			if err := archive.WriteHeader(header); err != nil {
				return err
			}
			_, err := archive.Write(data)
			return err
		}
		if err := add(manifestName, description); err != nil {
			return err
		}
		for _, rel := range sortedKeys(b.contents) {
			if err := add("home/"+rel, b.contents[rel]); err != nil {
				return err
			}
		}
		return errors.Join(archive.Close(), zipped.Close())
	})
}

func (b *bundle) writeFolder(folder string) error {
	if err := os.RemoveAll(filepath.Join(folder, "home")); err != nil {
		return err
	}
	description, err := b.manifestJSON()
	if err != nil {
		return err
	}
	if err := writeBytes(filepath.Join(folder, manifestName), description, 0o644); err != nil {
		return err
	}
	for rel, data := range b.contents {
		if err := writeBytes(filepath.Join(folder, "home", rel), data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func readBundleFile(path string) (*bundle, error) {
	file, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s doesn't exist", path)
	} else if err != nil {
		return nil, err
	}
	defer file.Close()
	unusable := func(err error) error { return fmt.Errorf("%s isn't a maison file: %w", path, err) }

	unzipped, err := gzip.NewReader(file)
	if err != nil {
		return nil, unusable(err)
	}
	// Read into memory rather than unpacked, so no name in the archive can
	// place a file anywhere.
	raw, total := map[string][]byte{}, int64(0)
	archive := tar.NewReader(unzipped)
	for {
		header, err := archive.Next()
		if err == io.EOF {
			break
		} else if err != nil {
			return nil, unusable(err)
		}
		if header.Typeflag != tar.TypeReg {
			continue
		}
		if total += header.Size; header.Size > maxFile || total > maxTotal {
			return nil, unusable(errors.New("its contents are too large"))
		}
		data, err := io.ReadAll(archive)
		if err != nil {
			return nil, unusable(err)
		}
		raw[header.Name] = data
	}
	return parseBundle(raw, path)
}

func readBundleFolder(folder, label string) (*bundle, error) {
	raw := map[string][]byte{}
	read := func(name string) error {
		path := filepath.Join(folder, name)
		if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(path)
		raw[name] = data
		return err
	}
	if err := read(manifestName); err != nil {
		return nil, err
	}
	if info, err := os.Lstat(filepath.Join(folder, "home")); err == nil && info.IsDir() {
		err := fs.WalkDir(os.DirFS(folder), "home", func(name string, entry fs.DirEntry, err error) error {
			if err != nil || !entry.Type().IsRegular() {
				return err
			}
			return read(name)
		})
		if err != nil {
			return nil, err
		}
	}
	return parseBundle(raw, label)
}

func parseBundle(raw map[string][]byte, label string) (*bundle, error) {
	data, ok := raw[manifestName]
	if !ok {
		return nil, fmt.Errorf("%s isn't a saved setup: it has no %s", label, manifestName)
	}
	b := &bundle{contents: map[string][]byte{}}
	m := &b.manifest
	damaged := func(format string, args ...any) (*bundle, error) {
		return nil, fmt.Errorf("%s is damaged: %s", label, fmt.Sprintf(format, args...))
	}
	// The format first: a later one may not fit this manifest at all.
	var version struct{ Format int }
	if err := json.Unmarshal(data, &version); err != nil {
		return damaged("%v", err)
	}
	if version.Format != formatVersion {
		return nil, fmt.Errorf("%s was saved in format %d; this maison reads %d", label, version.Format, formatVersion)
	}
	if err := json.Unmarshal(data, m); err != nil {
		return damaged("%v", err)
	}
	if m.Files == nil || m.Links == nil || m.Repos == nil || m.Packages == nil || m.AUR == nil {
		return damaged("part of its description is missing")
	}
	if !filepath.IsAbs(m.Home) {
		return damaged("its home folder is %q", m.Home)
	}

	for rel, info := range m.Files {
		if err := checkPath(rel); err != nil {
			return nil, err
		}
		if _, err := parseMode(info.Mode); err != nil {
			return damaged("bad permissions for %s", rel)
		}
		if b.contents[rel], ok = raw["home/"+rel]; !ok {
			return damaged("%s is missing", rel)
		}
	}
	for rel, target := range m.Links {
		if err := checkPath(rel); err != nil {
			return nil, err
		}
		if target == "" || strings.Contains(target, "\x00") {
			return damaged("bad link %s", rel)
		}
	}
	for rel, repo := range m.Repos {
		if err := checkPath(rel); err != nil {
			return nil, err
		}
		if !repoURL.MatchString(repo.URL) || !commitID.MatchString(repo.Commit) {
			return damaged("bad repository for %s", rel)
		}
	}
	for _, name := range slices.Concat(m.Packages, m.AUR) {
		if !packageName.MatchString(name) {
			return damaged("bad package name %q", name)
		}
	}
	for _, name := range m.Extensions {
		if !extensionName.MatchString(name) {
			return damaged("bad extension name %q", name)
		}
	}
	return b, nil
}

func parseMode(text string) (fs.FileMode, error) {
	mode, err := strconv.ParseUint(text, 8, 32)
	return fs.FileMode(mode) & 0o777, err
}
