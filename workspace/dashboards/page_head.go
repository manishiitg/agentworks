package dashboards

import (
	"encoding/base64"
	"html"
	"mime"
	"path"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A page's title, description and icon (#8954) are part of each saved revision, set by whoever saves it (usually an
// agent). They go into the head of every page people open (the browser tab's title and icon, and link previews),
// whatever the page's own HTML says.

const (
	maxDescription = 300
	maxIconBytes   = 32 << 10
)

var iconTypes = map[string]bool{".svg": true, ".png": true, ".ico": true, ".webp": true, ".jpg": true, ".jpeg": true, ".gif": true}

const iconRule = "icon must be one emoji (like 📊) or the path of an SVG, PNG, ICO, WebP, JPEG or GIF file in this page, at most 32 KB"

// resolveIcon is the saved form of a requested icon: the emoji itself, or the named file as a data: URL.
func resolveIcon(icon string, files map[string]string) (string, error) {
	icon = strings.TrimSpace(icon)
	if icon == "" {
		return "", nil
	}
	if strings.HasPrefix(icon, "data:image/") {
		if len(icon) > maxIconBytes || strings.ContainsAny(icon, `"'<> `) {
			return "", fail(400, iconRule)
		}
		return icon, nil
	}
	name := strings.TrimPrefix(icon, "./")
	if content, ok := files[name]; ok || strings.Contains(name, ".") {
		if !ok || !iconTypes[strings.ToLower(path.Ext(name))] {
			return "", fail(400, iconRule)
		}
		u := dataURL(name, content)
		if !strings.HasPrefix(u, "data:image/") || len(u) > maxIconBytes {
			return "", fail(400, iconRule)
		}
		return u, nil
	}
	if utf8.RuneCountInString(icon) > 8 || len(icon) > 32 {
		return "", fail(400, iconRule)
	}
	for _, r := range icon {
		if r < 0x80 && !unicode.IsDigit(r) && r != '#' && r != '*' {
			return "", fail(400, iconRule)
		}
	}
	return icon, nil
}

// ResolveIcon checks an icon given without a page (a workflow's, #8041): one emoji or a data:image URL.
func ResolveIcon(icon string) (string, error) { return resolveIcon(icon, nil) }

// IconURL is an icon as an image address: a data: URL as saved, or an emoji drawn as SVG. "" for no icon.
func IconURL(icon string) string {
	if icon == "" || strings.HasPrefix(icon, "data:") {
		return icon
	}
	svg := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100"><text x="50" y="50" dominant-baseline="central" text-anchor="middle" font-size="86">` + html.EscapeString(icon) + `</text></svg>`
	return "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(svg))
}

func cleanDescription(text string) (string, error) {
	text = strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(text) > maxDescription {
		return "", fail(400, "description must be at most 300 characters")
	}
	return text, nil
}

var (
	headTitle       = regexp.MustCompile(`(?is)<title\b[^>]*>.*?</title\s*>`)
	headIcon        = regexp.MustCompile(`(?i)<link\b[^>]*\brel\s*=\s*["']?(?:shortcut\s+)?icon\b[^>]*>`)
	headOGTitle     = regexp.MustCompile(`(?i)<meta\b[^>]*\bproperty\s*=\s*["']?og:title["']?[^>]*>`)
	headDescription = regexp.MustCompile(`(?i)<meta\b[^>]*\b(?:name|property)\s*=\s*["']?(?:description|og:description)["']?[^>]*>`)
	headOpening     = regexp.MustCompile(`(?is)^(?:\s|<!--.*?-->|<!doctype\s[^>]*>|<html(?:\s[^>]*)?>)*(?:<head(?:\s[^>]*)?>)?`)
)

// WithHead puts the snapshot's title, description and icon at the top of page's head, replacing the page's own.
func WithHead(page string, snap Snapshot) string {
	title := strings.TrimSpace(snap.Title)
	if title == "" && snap.Description == "" && snap.Icon == "" {
		return page
	}
	// Only the head's own tags are replaced: an inline SVG's <title> in the body stays.
	end := len(page)
	lower := strings.ToLower(page)
	for _, mark := range []string{"</head", "<body", "<svg"} {
		if i := strings.Index(lower, mark); i >= 0 && i < end {
			end = i
		}
	}
	head, rest := page[:end], page[end:]
	var b strings.Builder
	if title != "" {
		head = headOGTitle.ReplaceAllString(headTitle.ReplaceAllString(head, ""), "")
		b.WriteString("<title>" + html.EscapeString(title) + "</title>")
		b.WriteString(`<meta property="og:title" content="` + html.EscapeString(title) + `">`)
	}
	if snap.Description != "" {
		head = headDescription.ReplaceAllString(head, "")
		d := html.EscapeString(snap.Description)
		b.WriteString(`<meta name="description" content="` + d + `"><meta property="og:description" content="` + d + `">`)
	}
	if snap.Icon != "" {
		head = headIcon.ReplaceAllString(head, "")
		b.WriteString(`<link rel="icon" href="` + html.EscapeString(IconURL(snap.Icon)) + `">`)
	}
	at := len(headOpening.FindString(head))
	return head[:at] + b.String() + head[at:] + rest
}

const maxImageBytes = 2 << 20

var imageTypes = map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".webp": "image/webp", ".gif": "image/gif", ".svg": "image/svg+xml"}

const imageRule = "image must be the path of a PNG, JPEG, WebP, GIF or SVG file in this page, or a data:image URL of one, at most 2 MB"

// ImageOf is the snapshot's cover image (#8960): its bytes and type, from the file it names.
func ImageOf(snap Snapshot) ([]byte, string, error) {
	content, ok := snap.Files[snap.Image]
	kind := imageTypes[strings.ToLower(path.Ext(snap.Image))]
	if snap.Image == "" || !ok || kind == "" {
		return nil, "", fail(400, imageRule)
	}
	data := []byte(content)
	if rest, found := strings.CutPrefix(content, "data:"); found {
		meta, encoded, _ := strings.Cut(rest, ",")
		if media, _, err := mime.ParseMediaType(strings.TrimSuffix(meta, ";base64")); err != nil || !strings.HasPrefix(media, "image/") || !strings.HasSuffix(meta, ";base64") {
			return nil, "", fail(400, imageRule)
		}
		decoded, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return nil, "", fail(400, imageRule)
		}
		data = decoded
	} else if kind != "image/svg+xml" {
		return nil, "", fail(400, imageRule)
	}
	if len(data) == 0 || len(data) > maxImageBytes {
		return nil, "", fail(400, imageRule)
	}
	return data, kind, nil
}

// PreviewImageTag is the link-preview image of a public page, at its absolute address.
func PreviewImageTag(url string) string {
	if url == "" {
		return ""
	}
	u := html.EscapeString(url)
	return `<meta property="og:image" content="` + u + `"><meta name="twitter:card" content="summary_large_image"><meta name="twitter:image" content="` + u + `">`
}

// headComplete refuses a page an agent saved without what names it in tabs, lists and previews, saying all that is missing.
func headComplete(snap Snapshot) error {
	var missing []string
	if strings.TrimSpace(snap.Description) == "" {
		missing = append(missing, "description (one sentence on what the page is for)")
	}
	if snap.Icon == "" {
		missing = append(missing, "icon (one emoji, or an SVG/PNG file in the page)")
	}
	if !snap.Artifact && snap.Image == "" {
		missing = append(missing, "image (a 1200×630 PNG, JPEG or SVG cover picture: a file in the page or a data:image URL)")
	}
	if len(missing) == 0 {
		return nil
	}
	return fail(400, "Nothing was saved. Every page needs a title, description and icon, and every App also a cover image. Add: "+strings.Join(missing, "; ")+".")
}
