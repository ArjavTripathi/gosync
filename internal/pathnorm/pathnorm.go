package pathnorm

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"golang.org/x/text/unicode/norm"
)

const TempPrefix = ".gosync-tmp-"

var ErrInvalid = errors.New("invalid path")

var ignoredNames = map[string]bool{
	".ds_store":   true,
	"thumbs.db":   true,
	"desktop.ini": true,
	"ehthumbs.db": true,
	".localized":  true,
}

var reservedNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

func Normalize(rel string) string {
	p := strings.ReplaceAll(filepath.ToSlash(rel), "\\", "/")
	p = norm.NFC.String(p)
	p = path.Clean(p)
	p = strings.TrimPrefix(p, "./")
	if p == "." {
		return ""
	}
	return p
}

func ToOS(rel string) string {
	return filepath.FromSlash(rel)
}

func IgnoredName(name string) bool {
	if ignoredNames[strings.ToLower(name)] {
		return true
	}
	switch {
	case strings.HasPrefix(name, "._"),
		strings.HasPrefix(name, "~$"),
		strings.HasPrefix(name, TempPrefix),
		strings.HasPrefix(name, ".~lock."),
		strings.HasPrefix(name, ".#"),
		strings.HasSuffix(name, "~"),
		strings.HasSuffix(name, ".swp"),
		strings.HasSuffix(name, ".swx"),
		strings.HasSuffix(name, ".crdownload"),
		strings.HasSuffix(name, ".part"):
		return true
	}
	return false
}

func Ignored(rel string) bool {
	for _, seg := range strings.Split(rel, "/") {
		if IgnoredName(seg) {
			return true
		}
	}
	return false
}

func Validate(rel string) error {
	if rel == "" || strings.HasPrefix(rel, "/") || Normalize(rel) != rel {
		return fmt.Errorf("%w: %q is not a clean relative path", ErrInvalid, rel)
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == ".." || seg == "." || seg == "" {
			return fmt.Errorf("%w: %q escapes the sync root", ErrInvalid, rel)
		}
		if strings.ContainsAny(seg, "<>:\"\\|?*") {
			return fmt.Errorf("%w: %q contains characters Windows cannot store", ErrInvalid, rel)
		}
		for _, r := range seg {
			if r < 32 {
				return fmt.Errorf("%w: %q contains control characters", ErrInvalid, rel)
			}
		}
		if strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " ") {
			return fmt.Errorf("%w: %q ends with a dot or space", ErrInvalid, rel)
		}
		stem := strings.ToUpper(seg)
		if i := strings.IndexByte(stem, '.'); i >= 0 {
			stem = stem[:i]
		}
		if reservedNames[strings.TrimSpace(stem)] {
			return fmt.Errorf("%w: %q uses a reserved Windows name", ErrInvalid, rel)
		}
	}
	return nil
}

func FoldKey(rel string) string {
	return strings.ToLower(norm.NFC.String(rel))
}

func NFC(s string) string {
	return norm.NFC.String(s)
}
