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
	cardMargin            = 80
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
	blocks := []cardText{
		newCardText(bold, 76, 90, 3, color.RGBA{0x1f, 0x1b, 0x16, 0xff}, title),
		newCardText(regular, 36, 52, 3, color.RGBA{0x5f, 0x57, 0x4e, 0xff}, description),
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
			d := font.Drawer{Dst: img, Src: image.NewUniform(b.color), Face: b.face, Dot: fixed.P(cardMargin, y-b.leading/4)}
			d.DrawString(line)
		}
		y += gap
	}
	var out bytes.Buffer
	_ = png.Encode(&out, img)
	return out.Bytes()
}

type cardText struct {
	face    font.Face
	leading int
	color   color.Color
	lines   []string
}

func newCardText(f *sfnt.Font, size float64, leading, most int, c color.Color, text string) cardText {
	face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingFull})
	if err != nil {
		return cardText{}
	}
	var buf sfnt.Buffer
	text = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		if at, err := f.GlyphIndex(&buf, r); err != nil || at == 0 {
			return -1
		}
		return r
	}, text)
	return cardText{face, leading, c, cardLines(face, strings.Fields(text), most)}
}

// cardLines wraps words to the card's width; text past the last line ends in an ellipsis.
func cardLines(face font.Face, words []string, most int) []string {
	fits := func(s string) bool { return font.MeasureString(face, s).Ceil() <= cardWidth-2*cardMargin }
	cut := func(s string) string {
		letters := []rune(s)
		for len(letters) > 0 && !fits(string(letters)+"…") {
			letters = letters[:len(letters)-1]
		}
		return strings.TrimSpace(string(letters)) + "…"
	}
	lines := []string{}
	for _, word := range words {
		if last := len(lines) - 1; last >= 0 {
			if joined := lines[last] + " " + word; fits(joined) {
				lines[last] = joined
				continue
			} else if len(lines) == most {
				lines[last] = cut(joined)
				return lines
			}
		}
		if !fits(word) {
			word = cut(word)
		}
		lines = append(lines, word)
	}
	return lines
}
