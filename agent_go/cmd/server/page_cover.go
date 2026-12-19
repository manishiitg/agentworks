package server

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strings"
	"sync"
	"unicode"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

// A public page without a picture of its own still needs one (#9205): chat apps draw an empty grey box beside a link
// whose page offers none. This card is the page's title and description, drawn here without a browser, so it never fails
// and pages shared before it have one too.

const (
	cardWidth, cardHeight = 1200, 630
	cardText              = cardHeight - 2*30 // chat apps crop the picture to its middle square, so the text stays inside it
)

var cardFonts = sync.OnceValues(func() (bold, regular *sfnt.Font) {
	bold, _ = opentype.Parse(gobold.TTF)
	regular, _ = opentype.Parse(goregular.TTF)
	return bold, regular
})

// pageCard is the card as a PNG. Letters the built-in fonts lack (emoji, Hindi, Chinese) are left out.
func pageCard(title, description string) []byte {
	img := image.NewRGBA(image.Rect(0, 0, cardWidth, cardHeight))
	fill := func(r image.Rectangle, c color.Color) {
		draw.Draw(img, r, image.NewUniform(c), image.Point{}, draw.Src)
	}
	fill(img.Bounds(), color.RGBA{0xf6, 0xf2, 0xea, 0xff})
	fill(image.Rect(0, 0, cardWidth, 12), color.RGBA{0x0b, 0x7d, 0x85, 0xff})
	bold, regular := cardFonts()
	blocks := []cardBlock{
		newCardBlock(bold, []float64{72, 60, 48, 40}, 4, color.RGBA{0x1f, 0x1b, 0x16, 0xff}, title),
		newCardBlock(regular, []float64{30}, 4, color.RGBA{0x5f, 0x57, 0x4e, 0xff}, description),
	}
	height := 0
	for _, b := range blocks {
		height += len(b.lines) * b.leading
	}
	const gap = 28
	y := (cardHeight - height - gap) / 2
	for _, b := range blocks {
		for _, line := range b.lines {
			y += b.leading
			d := font.Drawer{Dst: img, Src: image.NewUniform(b.color), Face: b.face, Dot: fixed.P((cardWidth-font.MeasureString(b.face, line).Ceil())/2, y-b.leading/4)}
			d.DrawString(line)
		}
		y += gap
	}
	var out bytes.Buffer
	_ = png.Encode(&out, img)
	return out.Bytes()
}

type cardBlock struct {
	face    font.Face
	leading int
	color   color.Color
	lines   []string
}

// newCardBlock sets text at the first of sizes where all of it fits in most lines, else at the last one, cut short.
func newCardBlock(f *sfnt.Font, sizes []float64, most int, c color.Color, text string) cardBlock {
	var buf sfnt.Buffer
	words := strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		if at, err := f.GlyphIndex(&buf, r); err != nil || at == 0 {
			return -1
		}
		return r
	}, text))
	block := cardBlock{color: c}
	for _, size := range sizes {
		face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingFull})
		if err != nil {
			return cardBlock{}
		}
		whole := false
		block.face, block.leading = face, int(size*1.25)
		if block.lines, whole = cardLines(face, words, most); whole {
			break
		}
	}
	return block
}

// cardLines wraps words to the card's text width; whole is false when some had to be cut, ending in an ellipsis.
func cardLines(face font.Face, words []string, most int) (lines []string, whole bool) {
	fits := func(s string) bool { return font.MeasureString(face, s).Ceil() <= cardText }
	cut := func(s string) string {
		letters := []rune(s)
		for len(letters) > 0 && !fits(string(letters)+"…") {
			letters = letters[:len(letters)-1]
		}
		return strings.TrimSpace(string(letters)) + "…"
	}
	whole = true
	for _, word := range words {
		if last := len(lines) - 1; last >= 0 {
			if joined := lines[last] + " " + word; fits(joined) {
				lines[last] = joined
				continue
			} else if len(lines) == most {
				lines[last] = cut(joined)
				return lines, false
			}
		}
		if !fits(word) {
			word, whole = cut(word), false
		}
		lines = append(lines, word)
	}
	return lines, whole
}
