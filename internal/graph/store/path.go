package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

func resolvePath(p string) (string, error) {
	if !filepath.IsAbs(p) {
		wd, err := syscall.Getwd()
		if err != nil {
			return "", err
		}
		p = wd + string(filepath.Separator) + p
	}
	return resolveAbs(p, 0, true, false)
}

func resolveAbs(p string, links int, leaf, inSym bool) (string, error) {
	if links > 255 {
		return "", syscall.ELOOP
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	parent, seg := filepath.Split(strings.TrimRight(p, string(filepath.Separator)))
	if seg == ".." || (inSym && !leaf) {
		return "", os.ErrNotExist
	}
	r, err := resolveAbs(parent, links, false, inSym)
	if err != nil || seg == "." {
		return r, err
	}
	next := filepath.Join(r, seg)
	if fi, err := os.Lstat(next); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		if !leaf {
			return "", os.ErrNotExist
		}
		target, err := os.Readlink(next)
		if err != nil {
			return "", err
		}
		if _, tb := filepath.Split(target); tb == "" || tb == "." || tb == ".." {
			return "", fmt.Errorf("invalid store path %q", p)
		}
		if !filepath.IsAbs(target) {
			target = r + string(filepath.Separator) + target
		}
		return resolveAbs(target, links+1, true, true)
	}
	return next, nil
}
