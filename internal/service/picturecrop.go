// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// The picture the owner attached is kept whole. What the owner cropped it to
// is a fact about one use of it, written beside its hash wherever that use is
// named (a draft's attachments, an owner_message's pictures, a receipt):
//
//	<hash>                      the whole picture
//	<hash>#x,y,w,h              cropped to that rectangle, in its own pixels
//	<hash>#x,y,w,h~x,y,w,h      the same, with a crop still open on the pad
//
// The agent is sent a file made from the cropped pixels alone. The original,
// its hash and where it is kept go no further than this service and its pads.

const (
	// The long edge of what the agent is sent. The crop is taken first, so a
	// small area of interest keeps every pixel it has.
	agentPixels = 2048
	// The short edge of a tile's or a bubble's picture, for the pads: they
	// show its middle square.
	thumbPixels = 400
	// The most a decoded picture may hold (a header can claim anything).
	maxPicturePixels = 64_000_000
	// What pictureView answers for the long edge of a thumb, which depends on
	// the picture's shape (thumbLong).
	thumbView = -1
	// The longest edge a pad is given to draw.
	maxViewPixels = 8192
	agentQuality  = 90
	uprightJPEG   = 92
)

const badCrop = "That crop doesn't fit the picture. Open it and crop it again."

var errBadCrop = errors.New("invalid crop")

type pictureRef struct {
	Hash string
	Crop image.Rectangle // empty: the whole picture
}

func (r pictureRef) String() string {
	if r.Crop.Empty() {
		return r.Hash
	}
	return r.Hash + "#" + cropText(r.Crop)
}

func cropText(r image.Rectangle) string {
	return fmt.Sprintf("%d,%d,%d,%d", r.Min.X, r.Min.Y, r.Dx(), r.Dy())
}

func parseCrop(s string) (image.Rectangle, error) {
	parts := strings.Split(s, ",")
	if len(parts) != 4 {
		return image.Rectangle{}, errBadCrop
	}
	var n [4]int
	for i, p := range parts {
		v, err := strconv.Atoi(p)
		if err != nil || v < 0 || v > math.MaxInt32/2 {
			return image.Rectangle{}, errBadCrop
		}
		n[i] = v
	}
	if n[2] == 0 || n[3] == 0 {
		return image.Rectangle{}, errBadCrop
	}
	return image.Rect(n[0], n[1], n[0]+n[2], n[1]+n[3]), nil
}

// parsePictureRef never reads a crop it cannot make out as "the whole
// picture": that would send what the owner cut away.
func parsePictureRef(s string) (pictureRef, error) {
	s, _, _ = strings.Cut(s, "~") // a crop still open is not the owner's yet
	hash, crop, cropped := strings.Cut(s, "#")
	if !pictureName(hash) {
		return pictureRef{}, os.ErrNotExist
	}
	ref := pictureRef{Hash: hash}
	if cropped {
		r, err := parseCrop(crop)
		if err != nil {
			return pictureRef{}, err
		}
		ref.Crop = r
	}
	return ref, nil
}

// picturePixels is a picture's size as stored, or zeros when it cannot be read.
func picturePixels(data []byte) (int, int) {
	c, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return 0, 0
	}
	return c.Width, c.Height
}

func thumbLong(w, h int) int {
	return min(agentPixels, thumbPixels*max(w, h, 1)/max(min(w, h), 1))
}

func fits(data []byte, long, area int) bool {
	w, h := picturePixels(data)
	return w > 0 && (long == 0 || max(w, h) <= long) && (area == 0 || w <= area/h)
}

func decodePicture(data []byte) (image.Image, error) {
	c, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if c.Width <= 0 || c.Height <= 0 || c.Width > maxPicturePixels/c.Height {
		return nil, errors.New("the picture has too many pixels")
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	return img, err
}

// upright returns a JPEG whose EXIF says it is shown turned as one stored the
// way it is shown, so that a crop's pixels mean the same thing everywhere.
// Anything else is returned as it came.
func upright(data []byte, mime string) ([]byte, error) {
	if mime != "image/jpeg" {
		return data, nil
	}
	turn := jpegOrientation(data)
	if turn <= 1 {
		return data, nil
	}
	img, err := decodePicture(data)
	if err != nil {
		return nil, err
	}
	out, _, err := encodePicture(oriented(img, turn), mime, uprightJPEG, data)
	return out, err
}

// renderPicture makes a new file from the picture's pixels: crop (empty: all),
// then no larger than long on its long edge and area in all (0: no limit).
// Only pixels and their colour profile are carried over, so the result holds
// no thumbnail, EXIF, second image or trailing copy of the original.
func renderPicture(data []byte, mime string, crop image.Rectangle, long, area int) ([]byte, string, error) {
	img, err := decodePicture(data)
	if err != nil {
		return nil, "", err
	}
	b := img.Bounds()
	from := b
	if !crop.Empty() {
		from = crop.Add(b.Min)
		if !from.In(b) {
			return nil, "", errBadCrop
		}
	}
	w, h := from.Dx(), from.Dy()
	k := 1.0
	if long > 0 {
		k = min(k, float64(long)/float64(max(w, h)))
	}
	if area > 0 {
		k = min(k, math.Sqrt(float64(area)/(float64(w)*float64(h))))
	}
	to := image.Rect(0, 0, max(1, int(math.Round(float64(w)*k))), max(1, int(math.Round(float64(h)*k))))
	out := image.NewNRGBA(to)
	if to.Dx() == w && to.Dy() == h {
		draw.Draw(out, to, img, from.Min, draw.Src)
	} else {
		xdraw.CatmullRom.Scale(out, to, img, from, draw.Src, nil)
	}
	return encodePicture(out, mime, agentQuality, data)
}

// encodePicture writes a JPEG for a JPEG, and otherwise a PNG, which keeps
// transparency. A PNG too large to send is a JPEG on white. The colour
// profile is source's when both are the same kind of file.
func encodePicture(img image.Image, mime string, quality int, source []byte) ([]byte, string, error) {
	var out bytes.Buffer
	if mime != "image/jpeg" {
		if err := png.Encode(&out, img); err != nil {
			return nil, "", err
		}
		if out.Len() <= maxPictureBytes {
			if mime == "image/png" {
				return withPNGColour(out.Bytes(), source), "image/png", nil
			}
			return out.Bytes(), "image/png", nil
		}
		white := image.NewRGBA(image.Rect(0, 0, img.Bounds().Dx(), img.Bounds().Dy()))
		draw.Draw(white, white.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
		draw.Draw(white, white.Bounds(), img, img.Bounds().Min, draw.Over)
		img, source = white, nil
		out.Reset()
	}
	if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, "", err
	}
	if out.Len() > maxPictureBytes {
		return nil, "", errors.New("the picture is too large")
	}
	return withJPEGProfile(out.Bytes(), source), "image/jpeg", nil
}

// oriented turns a picture the way EXIF orientation 2 to 8 says it is shown.
func oriented(img image.Image, turn int) image.Image {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	src := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.Draw(src, src.Bounds(), img, b.Min, draw.Src)
	ow, oh := w, h
	if turn >= 5 {
		ow, oh = h, w
	}
	out := image.NewNRGBA(image.Rect(0, 0, ow, oh))
	for y := range oh {
		for x := range ow {
			sx, sy := x, y
			switch turn {
			case 2:
				sx = w - 1 - x
			case 3:
				sx, sy = w-1-x, h-1-y
			case 4:
				sy = h - 1 - y
			case 5:
				sx, sy = y, x
			case 6:
				sx, sy = y, h-1-x
			case 7:
				sx, sy = w-1-y, h-1-x
			case 8:
				sx, sy = w-1-y, x
			}
			copy(out.Pix[y*out.Stride+x*4:][:4], src.Pix[sy*src.Stride+sx*4:][:4])
		}
	}
	return out
}

// jpegSegments calls each with every marker segment before the pixels.
func jpegSegments(data []byte, each func(marker byte, whole, body []byte)) {
	if len(data) < 4 || data[0] != 0xff || data[1] != 0xd8 {
		return
	}
	for i := 2; i+4 <= len(data) && data[i] == 0xff; {
		marker := data[i+1]
		if marker == 0xff {
			i++
			continue
		}
		if marker == 0xda || marker == 0xd9 {
			return
		}
		n := int(binary.BigEndian.Uint16(data[i+2:]))
		if n < 2 || i+2+n > len(data) {
			return
		}
		each(marker, data[i:i+2+n], data[i+4:i+2+n])
		i += 2 + n
	}
}

func jpegOrientation(data []byte) int {
	turn := 1
	jpegSegments(data, func(marker byte, _, body []byte) {
		if marker != 0xe1 || turn != 1 || !bytes.HasPrefix(body, []byte("Exif\x00\x00")) {
			return
		}
		t := body[6:]
		if len(t) < 8 {
			return
		}
		var order binary.ByteOrder = binary.BigEndian
		if t[0] == 'I' {
			order = binary.LittleEndian
		}
		at := int(order.Uint32(t[4:]))
		if at < 8 || at+2 > len(t) {
			return
		}
		for i := range int(order.Uint16(t[at:])) {
			e := at + 2 + 12*i
			if e+12 > len(t) {
				return
			}
			if order.Uint16(t[e:]) == 0x0112 {
				if v := int(order.Uint16(t[e+8:])); v >= 1 && v <= 8 {
					turn = v
				}
				return
			}
		}
	})
	return turn
}

// tells says whether a JPEG holds more than its picture: EXIF and the like.
func tells(data []byte) bool {
	more := false
	jpegSegments(data, func(marker byte, _, _ []byte) {
		more = more || marker == 0xe1 || marker == 0xed || marker == 0xfe
	})
	return more
}

func withJPEGProfile(out, source []byte) []byte {
	var profile []byte
	jpegSegments(source, func(marker byte, whole, body []byte) {
		if marker == 0xe2 && bytes.HasPrefix(body, []byte("ICC_PROFILE\x00")) {
			profile = append(profile, whole...)
		}
	})
	if len(profile) == 0 {
		return out
	}
	return append(append(append(make([]byte, 0, len(out)+len(profile)), out[:2]...), profile...), out[2:]...)
}

const pngHead = 8 + 25 // the signature and IHDR

func withPNGColour(out, source []byte) []byte {
	if len(out) < pngHead || !bytes.HasPrefix(source, []byte("\x89PNG\r\n\x1a\n")) {
		return out
	}
	var colour []byte
	for i := 8; i+12 <= len(source); {
		n := int(binary.BigEndian.Uint32(source[i:]))
		if n < 0 || n > len(source)-i-12 {
			break
		}
		kind := string(source[i+4 : i+8])
		if kind == "IDAT" || kind == "PLTE" {
			break
		}
		if kind == "iCCP" || kind == "sRGB" || kind == "gAMA" || kind == "cHRM" || kind == "cICP" {
			colour = append(colour, source[i:i+12+n]...)
		}
		i += 12 + n
	}
	if len(colour) == 0 {
		return out
	}
	return append(append(append(make([]byte, 0, len(out)+len(colour)), out[:pngHead]...), colour...), out[pngHead:]...)
}

// agentPicture is the file the agent is sent for one use of a picture, and
// its name. The name is the sent file's own: the original's hash would say
// where the original is kept.
func agentPicture(dir string, ref pictureRef) (data []byte, name, mime string, err error) {
	data, mime, err = readPicture(dir, ref.Hash)
	if err != nil {
		return nil, "", "", err
	}
	// A whole picture that is small enough goes as it is unless a photo says
	// more than it shows (where it was taken). An animation is not cut to its
	// first frame unasked.
	if !ref.Crop.Empty() || mime != "image/gif" && (!fits(data, agentPixels, 0) || tells(data)) {
		out, kind, err := renderPicture(data, mime, ref.Crop, agentPixels, 0)
		switch {
		case err == nil:
			data, mime = out, kind
		case !ref.Crop.Empty():
			if errors.Is(err, errBadCrop) {
				return nil, "", "", err
			}
			return nil, "", "", fmt.Errorf("%w: %v", errBadCrop, err)
		}
	}
	sum := sha256.Sum256(data)
	return data, hex.EncodeToString(sum[:]) + pictureExt(mime), mime, nil
}

// pictureView is what a pad asks to draw: ?thumb=1 (small) or ?area=N (at
// most that many pixels), with ?crop=x,y,w,h. ok is false when it asked for
// neither, and is served the picture as it is kept.
func pictureView(q url.Values) (crop image.Rectangle, long, area int, ok bool, err error) {
	if s := q.Get("crop"); s != "" {
		if crop, err = parseCrop(s); err != nil {
			return
		}
		ok = true
	}
	long = maxViewPixels
	if q.Get("thumb") != "" {
		long, ok = thumbView, true
	}
	if s := q.Get("area"); s != "" {
		if area, err = strconv.Atoi(s); err != nil || area < 1 {
			err = errBadCrop
			return
		}
		ok = true
	}
	return
}

// Rendered views, kept in memory so that a chat drawn again is not decoded
// again. Any of them can be made anew.
type viewCache struct {
	mu    sync.Mutex
	order []string
	views map[string]view
	bytes int
}

type view struct {
	data []byte
	mime string
}

const maxViewCache = 64 << 20

var views = viewCache{views: map[string]view{}}

func (c *viewCache) get(key string) (view, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.views[key]
	return v, ok
}

func (c *viewCache) put(key string, v view) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.views[key]; ok {
		return
	}
	c.views[key], c.order, c.bytes = v, append(c.order, key), c.bytes+len(v.data)
	for c.bytes > maxViewCache && len(c.order) > 1 {
		c.bytes -= len(c.views[c.order[0]].data)
		delete(c.views, c.order[0])
		c.order = c.order[1:]
	}
}

func renderedView(dir, hash string, data []byte, mime string, crop image.Rectangle, long, area int) ([]byte, string, error) {
	if long == thumbView {
		w, h := picturePixels(data)
		if !crop.Empty() {
			w, h = crop.Dx(), crop.Dy()
		}
		long = thumbLong(w, h)
	}
	if crop.Empty() && fits(data, long, area) {
		return data, mime, nil
	}
	key := fmt.Sprintf("%s#%v/%d/%d", filepath.Join(dir, hash), crop, long, area)
	if v, ok := views.get(key); ok {
		return v.data, v.mime, nil
	}
	out, kind, err := renderPicture(data, mime, crop, long, area)
	if err != nil {
		return nil, "", err
	}
	views.put(key, view{out, kind})
	return out, kind, nil
}

// cropImage records what a picture waiting to be sent is cropped to, for the
// owner's other pads. The pad that cropped it also says so in its own draft,
// which is what its message carries.
func (l *session) cropImage(handle, crop string) (int, any, error) {
	if _, ok := l.pictureRecord(handle); !ok {
		return 422, pictureGone, nil
	}
	if crop != "" {
		r, err := parseCrop(crop)
		if err != nil {
			return 422, badCrop, nil
		}
		crop = cropText(r)
	}
	if l.user != nil && l.user.service.pictures != nil {
		if err := l.user.service.pictures.crop(handle, crop); err != nil {
			return 500, nil, err
		}
		if err := l.user.service.pictures.apply(l.chat.db); err != nil {
			return 500, nil, err
		}
		go l.user.service.sharePictures()
		return 200, record{"cropped": true}, nil
	}
	if err := l.chat.db.Exec("UPDATE picture SET crop = ? WHERE hash = ? AND message_id = ''", crop, handle); err != nil {
		return 500, nil, err
	}
	return 200, record{"cropped": true}, nil
}

func (b *pictureBook) crop(hash, crop string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	f, ok := b.rows[hash]
	if !ok || f.Message != "" || f.Crop == crop {
		return nil
	}
	f.Crop = crop
	return b.noteLocked(f)
}

// measure fills in the size of pictures kept before sizes were.
func (b *pictureBook) measure(dir string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for hash, f := range b.rows {
		if f.Width != 0 {
			continue
		}
		file, err := os.Open(filepath.Join(dir, hash))
		if err != nil {
			continue
		}
		c, _, err := image.DecodeConfig(file)
		file.Close()
		if err == nil {
			f.Width, f.Height = c.Width, c.Height
			b.rows[hash] = f
		}
	}
}
