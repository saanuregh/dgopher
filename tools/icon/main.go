// Icon draws the app's icon, resources/icon.png:
//
//	go run ./tools/icon
package main

import (
	_ "embed"
	"image/png"
	"log"
	"os"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The Go gopher climbing out of a database, as DBeaver's beaver is its
// namesake.
//
//go:embed gopher.svg
var gopherSVG []byte

func main() {
	art := ui.MustParseSVG(gopherSVG)
	img := ui.Render(func() {
		c := ui.Current()
		c.Root().Style(s.Background(s.Transparent))
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(100)).Children(func() {
			ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Radius(180), ui.GradientFill(ui.LinearGradient{From: s.Hex("#1e4b7a"), To: s.Hex("#0b1b33"), Angle: 135}), s.Shadow(s.BoxShadow{X: 0, Y: 12, Blur: 40, Spread: 0, Color: s.RGBA(0, 0, 0, 0.25)})).
				Children(func() {
					ui.Image(art).Style(s.Width(s.Fill), s.Height(s.Fill))
				})
		})
	}, 1024, 1024, 1)
	f, err := os.Create("resources/icon.png")
	if err != nil {
		log.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		f.Close()
		log.Fatal(err)
	}
	if err := f.Close(); err != nil {
		log.Fatal(err)
	}
}
