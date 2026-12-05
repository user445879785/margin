package main

import (
	"image"

	"margin-init/ui"
)

// Placeholders while a list loads (2026-12-05, the user: "at least load the shadows of the
// videos ... then the video will load like YouTube does"): grey cards where the pictures will
// be and grey bars where their titles will be, in place of a "Loading…" line.

// skelCards draws n card placeholders of w x h from x, y, gap apart, each with two title bars
// under it (none when lines is 0).
func skelCards(img *image.RGBA, x, y, w, h, gap, n, lines int) {
	fill := apCard2
	for i := 0; i < n; i++ {
		cx := x + i*(w+gap)
		if cx >= img.Rect.Max.X {
			break
		}
		ui.RoundRect(img, image.Rect(cx, y, cx+w, y+h), 16, fill)
		for l := 0; l < lines; l++ {
			bw := w - 20 - l*w/3
			ui.RoundRect(img, image.Rect(cx, y+h+20+l*40, cx+bw, y+h+44+l*40), 12, fill)
		}
	}
}

// skelListRows draws n wide-row placeholders (a picture and three lines at its right) from y,
// rowH apart; returns the y under them.
func skelListRows(img *image.RGBA, x, y, right, picW, picH, rowH, n int) int {
	fill := apCard2
	for i := 0; i < n; i++ {
		ui.RoundRect(img, image.Rect(x, y, x+picW, y+picH), 16, fill)
		tx := x + picW + 30
		tw := right - tx
		ui.RoundRect(img, image.Rect(tx, y+20, tx+tw*9/10, y+50), 12, fill)
		ui.RoundRect(img, image.Rect(tx, y+66, tx+tw*6/10, y+96), 12, fill)
		ui.RoundRect(img, image.Rect(tx, y+picH-50, tx+tw*4/10, y+picH-24), 12, fill)
		y += rowH
	}
	return y
}
