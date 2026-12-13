package runtime

import (
	"errors"
	"strings"
	"unicode/utf8"

	"example.com/cloud-code-sandbox/server/internal/catalog"
	"example.com/cloud-code-sandbox/server/internal/model"
)

func Template(lang string) model.Template { return catalog.Template(lang) }
func Validate(s model.Snapshot) error {
	if s.Template.Image == "" || s.Template != Template(s.Template.Language) {
		return errors.New("unavailable runtime template or invalid SANDBOX_* policy")
	}
	if len(s.Stdin) > 64<<10 || !utf8.ValidString(s.Stdin) || strings.ContainsRune(s.Stdin, 0) {
		return errors.New("invalid sandbox input")
	}
	return model.ValidateFiles(s.Template.Language, s.Files, s.Entry)
}
