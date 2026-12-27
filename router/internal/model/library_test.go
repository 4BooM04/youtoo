package model

import (
	"path/filepath"
	"testing"
)

func TestFlattenAndSanitize(t *testing.T) {
	lib := Library{
		Artists: []Artist{
			{
				Name: "AC/DC",
				Albums: []Album{
					{
						Album: "Back: In*Black?",
						Tracks: []Track{
							{Name: "Hells/Bells", Link: "etAIpkdhU9Q"},
							{Name: "Duplicate", Link: "https://music.youtube.com/watch?v=etAIpkdhU9Q"},
							{Name: "BadLink", Link: "not-a-valid-id"},
						},
					},
				},
			},
			{
				Name: "..",
				Albums: []Album{
					{
						Album: "",
						Tracks: []Track{
							{Name: "Song 2", Link: "dQw4w9WgXcQ"},
						},
					},
				},
			},
		},
	}

	items, invalid := lib.Flatten()
	if invalid != 1 {
		t.Fatalf("expected 1 invalid link, got %d", invalid)
	}
	if len(items) != 2 {
		t.Fatalf("expected 2 deduplicated items, got %d", len(items))
	}

	got0 := items[0].RelBase()
	want0 := filepath.Join("AC_DC", "Back_ In_Black_", "Hells_Bells")
	if got0 != want0 {
		t.Fatalf("expected %q, got %q", want0, got0)
	}

	got1 := items[1].RelBase()
	want1 := filepath.Join("Unknown", "Singles", "Song 2")
	if got1 != want1 {
		t.Fatalf("expected %q, got %q", want1, got1)
	}
}
