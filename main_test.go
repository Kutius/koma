package main

import (
	"os"
	"path/filepath"
	"testing"

	"koma/internal/icons"
)

// TestGenerateAppIcon regenerates resources/icon.png when KOMA_GEN_ICON=1 is set.
func TestGenerateAppIcon(t *testing.T) {
	if os.Getenv("KOMA_GEN_ICON") != "1" {
		return
	}
	if err := os.WriteFile(filepath.Join("resources", "icon.png"), icons.AppIconPNG(512), 0o644); err != nil {
		t.Fatalf("write icon.png: %v", err)
	}
}
