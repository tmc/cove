package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/jpeg"
)

const (
	tileSize      = 64
	maxDirtyTiles = 96
)

type screenFrame struct {
	width      int
	height     int
	curPixels  []byte
	prevPixels []byte
	tiles      [maxDirtyTiles + 1]rect
	rgba       *image.RGBA
	tileRGBA   *image.RGBA
}

type rect struct {
	x, y, w, h int
}

// findDirtyTiles stops at the first tile that requires a full JPEG frame.
// The result is valid until the next call.
func (c *screenFrame) findDirtyTiles() []rect {
	dirty := c.tiles[:0]
	for y := 0; y < c.height; y += tileSize {
		h := min(tileSize, c.height-y)
		lo, hi := y*c.width*4, (y+h)*c.width*4
		if bytes.Equal(c.curPixels[lo:hi], c.prevPixels[lo:hi]) {
			continue
		}
		for x := 0; x < c.width; x += tileSize {
			w := min(tileSize, c.width-x)
			for row := y; row < y+h; row++ {
				start := (row*c.width + x) * 4
				end := start + w*4
				if !bytes.Equal(c.curPixels[start:end], c.prevPixels[start:end]) {
					dirty = append(dirty, rect{x, y, w, h})
					if len(dirty) > maxDirtyTiles {
						return dirty
					}
					break
				}
			}
		}
	}
	return dirty
}

func (c *screenFrame) commitTile(r rect) {
	w := c.width
	for y := r.y; y < r.y+r.h; y++ {
		start := (y*w + r.x) * 4
		end := start + r.w*4
		copy(c.prevPixels[start:end], c.curPixels[start:end])
	}
}

func (c *screenFrame) commitAll() {
	copy(c.prevPixels, c.curPixels)
}

func (c *screenFrame) toRGBAImage() *image.RGBA {
	w, h := c.width, c.height
	if c.rgba == nil {
		c.rgba = image.NewRGBA(image.Rect(0, 0, w, h))
	}
	img := c.rgba
	for i := 0; i < len(c.curPixels); i += 4 {
		img.Pix[i] = c.curPixels[i+2]
		img.Pix[i+1] = c.curPixels[i+1]
		img.Pix[i+2] = c.curPixels[i]
		img.Pix[i+3] = 0xff
	}
	return img
}

func (c *screenFrame) buildCoverectPayload(dirty []rect) []byte {
	var buf bytes.Buffer
	c.buildCoverectPayloadInto(dirty, &buf)
	return buf.Bytes()
}

func (c *screenFrame) buildCoverectPayloadInto(dirty []rect, buf *bytes.Buffer) []byte {
	size := 14 + 13*len(dirty)
	for _, r := range dirty {
		size += r.w * r.h * 4
	}
	buf.Reset()
	buf.Grow(size)
	buf.WriteString("COVERECT")
	var hdr [6]byte
	binary.BigEndian.PutUint16(hdr[0:2], uint16(c.width))
	binary.BigEndian.PutUint16(hdr[2:4], uint16(c.height))
	binary.BigEndian.PutUint16(hdr[4:6], uint16(len(dirty)))
	buf.Write(hdr[:])

	w := c.width
	for _, r := range dirty {
		var rHdr [13]byte
		binary.BigEndian.PutUint16(rHdr[0:2], uint16(r.x))
		binary.BigEndian.PutUint16(rHdr[2:4], uint16(r.y))
		binary.BigEndian.PutUint16(rHdr[4:6], uint16(r.w))
		binary.BigEndian.PutUint16(rHdr[6:8], uint16(r.h))
		rHdr[8] = 3 // format 3 = raw BGRA
		tileLen := uint32(r.w * r.h * 4)
		binary.BigEndian.PutUint32(rHdr[9:13], tileLen)
		buf.Write(rHdr[:])

		for y := r.y; y < r.y+r.h; y++ {
			rowStart := (y*w + r.x) * 4
			rowEnd := rowStart + r.w*4
			buf.Write(c.curPixels[rowStart:rowEnd])
		}
	}
	return buf.Bytes()
}

func (c *screenFrame) buildCoverectJPEGPayloadInto(dirty []rect, quality int, buf *bytes.Buffer, tileBuf *bytes.Buffer) ([]byte, error) {
	if c.tileRGBA == nil {
		c.tileRGBA = image.NewRGBA(image.Rect(0, 0, tileSize, tileSize))
	}
	buf.Reset()
	buf.Grow(14 + len(dirty)*2048)
	buf.WriteString("COVERECT")
	var hdr [6]byte
	binary.BigEndian.PutUint16(hdr[0:2], uint16(c.width))
	binary.BigEndian.PutUint16(hdr[2:4], uint16(c.height))
	binary.BigEndian.PutUint16(hdr[4:6], uint16(len(dirty)))
	buf.Write(hdr[:])

	w := c.width
	opts := &jpeg.Options{Quality: quality}
	for _, r := range dirty {
		sub := c.tileRGBA.SubImage(image.Rect(0, 0, r.w, r.h)).(*image.RGBA)
		for row := 0; row < r.h; row++ {
			srcRow := ((r.y+row)*w + r.x) * 4
			dstRow := row * sub.Stride
			for col := 0; col < r.w; col++ {
				s := srcRow + col*4
				d := dstRow + col*4
				sub.Pix[d] = c.curPixels[s+2]
				sub.Pix[d+1] = c.curPixels[s+1]
				sub.Pix[d+2] = c.curPixels[s]
				sub.Pix[d+3] = 0xff
			}
		}
		tileBuf.Reset()
		if err := jpeg.Encode(tileBuf, sub, opts); err != nil {
			return nil, err
		}
		var rHdr [13]byte
		binary.BigEndian.PutUint16(rHdr[0:2], uint16(r.x))
		binary.BigEndian.PutUint16(rHdr[2:4], uint16(r.y))
		binary.BigEndian.PutUint16(rHdr[4:6], uint16(r.w))
		binary.BigEndian.PutUint16(rHdr[6:8], uint16(r.h))
		rHdr[8] = 1 // format 1 = JPEG tile
		binary.BigEndian.PutUint32(rHdr[9:13], uint32(tileBuf.Len()))
		buf.Write(rHdr[:])
		buf.Write(tileBuf.Bytes())
	}
	return buf.Bytes(), nil
}

func (c *screenFrame) buildCoverectHeartbeatInto(buf *bytes.Buffer) []byte {
	buf.Reset()
	buf.Grow(14)
	buf.WriteString("COVERECT")
	var hdr [6]byte
	binary.BigEndian.PutUint16(hdr[0:2], uint16(c.width))
	binary.BigEndian.PutUint16(hdr[2:4], uint16(c.height))
	binary.BigEndian.PutUint16(hdr[4:6], 0)
	buf.Write(hdr[:])
	return buf.Bytes()
}

func (c *screenFrame) encodeFullJPEGInto(quality int, buf *bytes.Buffer) ([]byte, error) {
	buf.Reset()
	if err := jpeg.Encode(buf, c.toRGBAImage(), &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
