package model

import (
	"errors"
	"io/fs"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"
)

var (
	ErrNotFound = errors.New("not found")
	ErrInvalid  = errors.New("invalid input")
	ErrConflict = errors.New("revision conflict")
	ErrQuota    = errors.New("quota exceeded")
	ErrKey      = errors.New("idempotency conflict")
	ErrLease    = errors.New("invalid lease")
	ErrActive   = errors.New("active runs")
	segment     = regexp.MustCompile(`^[\pL\pN_][\pL\pN_.-]*$`)
)

func ValidateFiles(language string, files map[string]string, entry string) error {
	ext := map[string]string{"python": ".py", "node": ".js"}[language]
	if _, ok := files[entry]; !ok || ext == "" || path.Ext(entry) != ext || len(files) > 20 {
		return ErrInvalid
	}
	total := 0
	for name, data := range files {
		total += len(data)
		if len(name) > 160 || !fs.ValidPath(name) || len(data) > 64<<10 || total > 256<<10 || !utf8.ValidString(data) || strings.ContainsRune(data, 0) {
			return ErrInvalid
		}
		for _, part := range strings.Split(name, "/") {
			if !segment.MatchString(part) {
				return ErrInvalid
			}
		}
		for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
			if _, dup := files[dir]; dup {
				return ErrInvalid
			}
		}
	}
	return nil
}
