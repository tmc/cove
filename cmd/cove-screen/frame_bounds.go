package main

const maxScreenDim = 8192

func validScreenDimensions(w, h int) bool {
	return w > 0 && h > 0 && w <= maxScreenDim && h <= maxScreenDim
}

func drawAnimateBox(pixels []byte, width, height, frameIdx int) {
	if width <= 0 || height <= 0 || len(pixels) < width*height*4 {
		return
	}
	boxW := min(160, width)
	boxH := min(120, height)
	spanX := max(1, width-boxW+1)
	spanY := max(1, height-boxH+1)
	boxX := (frameIdx * 16) % spanX
	boxY := (frameIdx * 10) % spanY
	if boxX < 0 {
		boxX = 0
	}
	if boxY < 0 {
		boxY = 0
	}
	color := byte(0xFF)
	if frameIdx%2 == 0 {
		color = 0x80
	}
	for y := boxY; y < boxY+boxH; y++ {
		rowStart := (y*width + boxX) * 4
		for x := 0; x < boxW*4; x += 4 {
			pixels[rowStart+x] = color
			pixels[rowStart+x+1] = ^color
			pixels[rowStart+x+2] = color
		}
	}
}
