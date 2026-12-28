package service

import (
	"context"
	"maps"
	"net/url"
	"regexp"
	"strings"

	"github.com/krau/ManyACG/internal/infra/source"
	"github.com/krau/ManyACG/internal/model/dto"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/krau/ManyACG/internal/shared/errs"
	"github.com/krau/ManyACG/pkg/strutil"
)

const maxCandidateURLsPerText = 5

var candidateURLRegexp = regexp.MustCompile(`(?i)(?:https?://|manyacg://manual/)[^\s<>'"` + "`" + `\x{3000}-\x{303f}\x{ff00}-\x{ffef}]+`)

func (s *Service) FindSourceURL(text string) string {
	text = strings.ReplaceAll(text, "\n", " ")
	for _, sou := range s.namers {
		if url, ok := sou.MatchesSourceURL(text); ok {
			return url
		}
	}
	return ""
}

// FindSourceURLInText matches registered crawler source URLs first; if none matches,
// it extracts candidate HTTP(S) or manyacg://manual/ URLs from text, normalizes them,
// and returns the stored canonical source_url when a matching artwork exists in the database.
func (s *Service) FindSourceURLInText(ctx context.Context, text string) string {
	if urlStr := s.FindSourceURL(text); urlStr != "" {
		return urlStr
	}
	if ctx == nil || s.repos == nil || !containsCandidateURLScheme(text) {
		return ""
	}
	candidates := extractCandidateURLs(text, maxCandidateURLsPerText)
	for _, raw := range candidates {
		for _, lookupURL := range buildStoredURLCandidates(raw) {
			aw, err := s.GetArtworkByURL(ctx, lookupURL)
			if err == nil && aw != nil {
				return aw.SourceURL
			}
		}
	}
	return ""
}

func containsCandidateURLScheme(text string) bool {
	lower := strings.ToLower(text)
	return strings.Contains(lower, "http://") ||
		strings.Contains(lower, "https://") ||
		strings.Contains(lower, "manyacg://manual/")
}

func extractCandidateURLs(text string, maxCount int) []string {
	matches := candidateURLRegexp.FindAllString(text, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, min(len(matches), maxCount))
	out := make([]string, 0, min(len(matches), maxCount))
	for _, m := range matches {
		cleaned := trimCandidateURLPunctuation(m)
		if cleaned == "" {
			continue
		}
		if _, dup := seen[cleaned]; dup {
			continue
		}
		seen[cleaned] = struct{}{}
		out = append(out, cleaned)
		if maxCount > 0 && len(out) >= maxCount {
			break
		}
	}
	return out
}

func trimCandidateURLPunctuation(raw string) string {
	s := strings.TrimSpace(raw)
	for len(s) > 0 {
		last := s[len(s)-1]
		switch last {
		case '.', ',', ';', ':', '!', '?', '}':
			s = s[:len(s)-1]
		case ')':
			if strings.Count(s, "(") < strings.Count(s, ")") {
				s = s[:len(s)-1]
			} else {
				return s
			}
		case ']':
			if strings.Count(s, "[") < strings.Count(s, "]") {
				s = s[:len(s)-1]
			} else {
				return s
			}
		default:
			return s
		}
	}
	return s
}

func buildStoredURLCandidates(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "manyacg://manual/") {
		idPart := strings.TrimSpace(trimmed[len("manyacg://manual/"):])
		if idPart == "" {
			return nil
		}
		exact := "manyacg://manual/" + idPart
		lowered := "manyacg://manual/" + strings.ToLower(idPart)
		if lowered != exact {
			return []string{exact, lowered}
		}
		return []string{exact}
	}

	normalized, err := NormalizeImportSourceURL(trimmed)
	if err != nil || normalized == "" {
		return nil
	}
	candidates := []string{normalized}
	if u, err := url.Parse(normalized); err == nil && u.RawQuery == "" {
		if strings.HasSuffix(u.Path, "/") && u.Path != "/" {
			u2 := *u
			u2.Path = strings.TrimRight(u2.Path, "/")
			if alt := u2.String(); alt != normalized {
				candidates = append(candidates, alt)
			}
		} else if u.Path != "" && !strings.HasSuffix(u.Path, "/") {
			u2 := *u
			u2.Path += "/"
			if alt := u2.String(); alt != normalized {
				candidates = append(candidates, alt)
			}
		}
	}
	return candidates
}

// GetArtworkInfo fetches artwork details from the configured fetcher.
func (s *Service) GetArtworkInfo(ctx context.Context, sourceURL string) (*dto.FetchedArtwork, error) {
	if s.fetcher == nil {
		return nil, errs.ErrUnsupportedSource
	}
	return s.fetcher.GetArtworkInfo(ctx, sourceURL)
}

func (s *Service) PrettyFileName(artwork shared.ArtworkLike, picture shared.PictureLike) string {
	for _, sou := range s.namers {
		if _, ok := sou.MatchesSourceURL(artwork.GetSourceURL()); ok {
			return sou.PrettyFileName(artwork, picture)
		}
	}
	ext, _ := strutil.GetFileExtFromURL(picture.GetOriginal())
	if ext == "" && strings.HasPrefix(picture.GetOriginal(), "upload://") {
		if idx := strings.LastIndex(picture.GetOriginal(), "."); idx > strings.LastIndex(picture.GetOriginal(), "/") {
			ext = picture.GetOriginal()[idx:]
		}
	}
	return strings.ToLower(strutil.MD5Hash(picture.GetOriginal())) + ext
}

func (s *Service) SourcePollers() map[shared.SourceType]source.ArtworkPoller {
	return maps.Clone(s.pollers)
}
