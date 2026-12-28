package utils

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/mymmrac/telego"
)

func TestMessageImageFileID(t *testing.T) {
	tests := []struct {
		name    string
		message *telego.Message
		want    string
	}{
		{
			name: "photo uses largest size",
			message: &telego.Message{Photo: []telego.PhotoSize{
				{FileID: "small", Width: 160, Height: 160},
				{FileID: "large", Width: 1280, Height: 1280},
			}},
			want: "large",
		},
		{
			name: "image document uses original file",
			message: &telego.Message{Document: &telego.Document{
				FileID:    "original",
				MimeType:  "image/png",
				Thumbnail: &telego.PhotoSize{FileID: "thumbnail"},
			}},
			want: "original",
		},
		{
			name:    "image document without MIME type",
			message: &telego.Message{Document: &telego.Document{FileID: "original", FileName: "picture.jpg"}},
			want:    "original",
		},
		{
			name: "image document with generic MIME type",
			message: &telego.Message{Document: &telego.Document{
				FileID:   "original",
				FileName: "picture.WEBP",
				MimeType: "application/octet-stream",
			}},
			want: "original",
		},
		{
			name: "non-image MIME type takes precedence over filename",
			message: &telego.Message{Document: &telego.Document{
				FileID:   "document",
				FileName: "document.png",
				MimeType: "application/pdf",
			}},
		},
		{
			name:    "non-image filename without MIME type",
			message: &telego.Message{Document: &telego.Document{FileID: "document", FileName: "document.pdf"}},
		},
		{
			name:    "text message",
			message: &telego.Message{Text: "not an image"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := messageImageFileID(tt.message); got != tt.want {
				t.Errorf("messageImageFileID() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestArtworkHTMLCaptionManualSourceURL(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte("[telegram]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	origWD, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if origWD != "" {
			_ = os.Chdir(origWD)
		}
	})
	_ = runtimecfg.Get()

	manual := &entity.Artwork{
		Title:      "No Source Art",
		SourceType: shared.SourceTypeManual,
		SourceURL:  "manyacg://manual/678901234567890123456789",
		Artist:     &entity.Artist{Name: "Unknown"},
	}
	gotManual := ArtworkHTMLCaption(manual)
	if strings.Contains(gotManual, "<a href=") {
		t.Fatalf("expected non-HTTP manual source_url not to emit <a> tag, got %q", gotManual)
	}
	if !strings.Contains(gotManual, "<b>No Source Art</b>") || !strings.Contains(gotManual, "<b>Unknown</b>") {
		t.Fatalf("expected title and artist in manual caption, got %q", gotManual)
	}

	fanbox := &entity.Artwork{
		Title:      "Fanbox Art",
		SourceType: shared.SourceTypeFanbox,
		SourceURL:  "https://creator.fanbox.cc/posts/12345",
		Artist:     &entity.Artist{Name: "Creator"},
	}
	gotFanbox := ArtworkHTMLCaption(fanbox)
	if !strings.Contains(gotFanbox, "<a href='https://creator.fanbox.cc/posts/12345'><b>Fanbox Art</b></a>") {
		t.Fatalf("expected HTTP source_url to emit clickable link, got %q", gotFanbox)
	}
}

func TestFormatArtworkTitleHTML(t *testing.T) {
	if got := FormatArtworkTitleHTML("https://creator.fanbox.cc/posts/1", "A & B"); got != `<a href="https://creator.fanbox.cc/posts/1">A &amp; B</a>` {
		t.Fatalf("unexpected HTTP title HTML: %q", got)
	}
	if got := FormatArtworkTitleHTML("manyacg://manual/678901234567890123456789", "A & B"); got != `<b>A &amp; B</b>` {
		t.Fatalf("unexpected manual title HTML: %q", got)
	}
}
