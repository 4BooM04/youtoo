package syncer

import (
	"os"
	"path/filepath"
	"testing"

	"youtoo/internal/model"
)

func TestComputeDiffSkipsManifestAndDiskFiles(t *testing.T) {
	dir := t.TempDir()

	// Pre-populate one track on disk without manifest entry (filesystem fallback)
	existingPath := filepath.Join(dir, "Artist One", "Album One", "Track One.m4a")
	if err := os.MkdirAll(filepath.Dir(existingPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(existingPath, []byte("audio-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Pre-populate second track via manifest
	m, err := LoadManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	customRel := filepath.Join("Artist One", "Album One", "Track Two.opus")
	customFull := filepath.Join(dir, customRel)
	if err := os.WriteFile(customFull, []byte("opus-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := m.Record(model.SyncItem{
		Artist: "Artist One",
		Album:  "Album One",
		Track:  "Track Two",
		Link:   "bbbbbbbbbbb",
	}, customRel); err != nil {
		t.Fatal(err)
	}

	lib := model.Library{
		Artists: []model.Artist{
			{
				Name: "Artist One",
				Albums: []model.Album{
					{
						Album: "Album One",
						Tracks: []model.Track{
							{Name: "Track One", Link: "aaaaaaaaaaa"},
							{Name: "Track Two", Link: "bbbbbbbbbbb"},
							{Name: "Track Three", Link: "ccccccccccc"},
						},
					},
				},
			},
		},
	}

	diff, _, err := ComputeDiff(dir, lib)
	if err != nil {
		t.Fatal(err)
	}
	if diff.Total != 3 || diff.Existing != 2 || len(diff.ToDownload) != 1 {
		t.Fatalf("unexpected diff: %+v", diff)
	}
	if diff.ToDownload[0].Link != "ccccccccccc" {
		t.Fatalf("expected ccccccccccc to download, got %s", diff.ToDownload[0].Link)
	}
}
