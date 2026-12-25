// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	stddraw "image/draw"
	"image/jpeg"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // Signal pictures come as JPEG, PNG or WebP
)

const (
	// The most of a picture that is read, as the sender answers it, and the
	// most it may be across.
	outboundAvatarBytes = 1 << 20
	outboundAvatarSide  = 4096
	// What a card is given: three pixels to the point at 44 points, near enough.
	outboundAvatarSize = 128
)

// outboundAvatar is a person's Signal picture as the message card shows it,
// from the sender's base64: the middle square of it, small, made again here
// as a plain JPEG. Whoever chose the picture chose its bytes, so no device is
// given them, only pixels drawn on this Mac. nil when there is none, or it is
// not a picture: the card shows initials.
func outboundAvatar(data string) []byte {
	if data == "" || len(data) > base64.StdEncoding.EncodedLen(outboundAvatarBytes) {
		return nil
	}
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return nil
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || config.Width < 1 || config.Height < 1 || config.Width > outboundAvatarSide || config.Height > outboundAvatarSide {
		return nil
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	at := img.Bounds()
	side := min(at.Dx(), at.Dy())
	middle := image.Rect(0, 0, side, side).Add(at.Min).Add(image.Pt((at.Dx()-side)/2, (at.Dy()-side)/2))
	small := image.NewRGBA(image.Rect(0, 0, outboundAvatarSize, outboundAvatarSize))
	stddraw.Draw(small, small.Bounds(), image.NewUniform(color.White), image.Point{}, stddraw.Src)
	xdraw.CatmullRom.Scale(small, small.Bounds(), img, middle, xdraw.Over, nil)
	var out bytes.Buffer
	if jpeg.Encode(&out, small, &jpeg.Options{Quality: 85}) != nil {
		return nil
	}
	return out.Bytes()
}
