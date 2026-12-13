// Package catalog defines trusted, versioned interpreter templates.
package catalog

import (
	"os"
	"strconv"

	"example.com/cloud-code-sandbox/server/internal/model"
)

// Keep in sync with sandbox-images/*/image.lock. A test enforces this.
const (
	pythonImage = "docker.io/library/python@sha256:f0fa218d5b06f9b9235024fa061cde2cb141f726de52134471053d2d9b5324a3"
	nodeImage   = "docker.io/library/node@sha256:115c0283a4266dd3efe6c0cd3841738842d8fd66fb8b4fd2eebbaee2ff7d27b8"
)

func bound(key string, min, max int) int {
	s := os.Getenv("SANDBOX_" + key)
	if s == "" {
		return max
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < min || n > max {
		return 0
	}
	return n
}

// Template is shared by the API and Runner. Neither accepts client policies.
func Template(language string) model.Template {
	l := model.Limits{
		Seconds: bound("SECONDS", 1, 10), MemoryMiB: bound("MEMORY_MIB", 128, 512),
		CPUs: bound("CPUS", 1, 1), Pids: bound("PIDS", 32, 64), DiskMiB: bound("DISK_MIB", 2, 32),
		OutputBytes: bound("OUTPUT_BYTES", 1024, 1<<20),
	}
	if l.Seconds == 0 || l.MemoryMiB == 0 || l.CPUs == 0 || l.Pids == 0 || l.DiskMiB == 0 || l.OutputBytes == 0 {
		return model.Template{}
	}
	t := model.Template{Language: language, Network: "none", Limits: l}
	switch language {
	case "python":
		t.Version, t.Image = "3.13.18", pythonImage
	case "node":
		t.Version, t.Image = "24.24.0", nodeImage
	default:
		return model.Template{}
	}
	return t
}
