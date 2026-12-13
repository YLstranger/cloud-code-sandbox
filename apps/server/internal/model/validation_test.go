package model

import (
	"strings"
	"testing"
)

func TestPathsAndLimits(t *testing.T) {
	for _, path := range []string{"../x.py", "/abs.py", "a//b.py", "C:\\x.py", "x/./y.py", "--eval.py", "a\x00.py", "x.js", "x/../b.py", "a\\b.py"} {
		if ValidateFiles("python", map[string]string{path: ""}, path) == nil {
			t.Fatal("accepted", path)
		}
	}
	for _, files := range []map[string]string{
		{"x.py": strings.Repeat("a", 65537)}, {"x.py": "\xff"}, {"x.py": "", "a": "", "a/b": ""},
	} {
		if ValidateFiles("python", files, "x.py") == nil {
			t.Fatal("bad files")
		}
	}
	if ValidateFiles("node", map[string]string{"目录/一.js": ""}, "目录/一.js") != nil {
		t.Fatal("valid Unicode path")
	}
}
