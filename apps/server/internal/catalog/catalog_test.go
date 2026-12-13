package catalog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"example.com/cloud-code-sandbox/server/internal/model"
)

func TestPinnedImages(t *testing.T) {
	for _, lang := range []string{"python", "node"} {
		data, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "sandbox-images", lang, "image.lock"))
		if err != nil {
			t.Fatal(err)
		}
		template := Template(lang)
		if template.Image != strings.TrimSpace(string(data)) || template.Network != "none" || template.Language != lang {
			t.Fatalf("policy drift: %+v", template)
		}
	}
	if Template("other") != (model.Template{}) {
		t.Fatal("unknown runtime accepted")
	}
}

func TestPolicyBounds(t *testing.T) {
	for k, v := range map[string]string{"SECONDS": "11", "PIDS": "0", "DISK_MIB": "-1", "MEMORY_MIB": "513", "CPUS": "2", "OUTPUT_BYTES": "many"} {
		t.Run(k, func(t *testing.T) {
			t.Setenv("SANDBOX_"+k, v)
			if Template("python") != (model.Template{}) {
				t.Fatal("invalid policy accepted")
			}
		})
	}
}
