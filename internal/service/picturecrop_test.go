// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Every pixel says where it is, so a cut that is off by one, turned or
// mirrored cannot pass.
func mapPixel(x, y int) color.NRGBA {
	return color.NRGBA{uint8(x), uint8(y), uint8(x>>8<<4 | y>>8), 255}
}

func mapPicture(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetNRGBA(x, y, mapPixel(x, y))
		}
	}
	return img
}

func pngOf(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func pngChunk(kind, body string) []byte {
	out := binary.BigEndian.AppendUint32(nil, uint32(len(body)))
	out = append(out, kind+body...)
	return binary.BigEndian.AppendUint32(out, crc32.ChecksumIEEE(out[4:]))
}

func exifJPEG(t *testing.T, img image.Image, turn uint16, preview []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	tiff := []byte("II*\x00\x08\x00\x00\x00\x01\x00\x12\x01\x03\x00\x01\x00\x00\x00")
	tiff = binary.LittleEndian.AppendUint16(tiff, turn)
	tiff = append(tiff, 0, 0, 0, 0, 0, 0)
	body := append(append([]byte("Exif\x00\x00"), tiff...), preview...)
	seg := binary.BigEndian.AppendUint16([]byte{0xff, 0xe1}, uint16(len(body)+2))
	return append(append(append([]byte{}, b.Bytes()[:2]...), append(seg, body...)...), b.Bytes()[2:]...)
}

func near(a, b color.Color, within int) bool {
	ar, ag, ab, _ := a.RGBA()
	br, bg, bb, _ := b.RGBA()
	for _, d := range []int{int(ar>>8) - int(br>>8), int(ag>>8) - int(bg>>8), int(ab>>8) - int(bb>>8)} {
		if d > within || d < -within {
			return false
		}
	}
	return true
}

func TestPictureRef(t *testing.T) {
	h := strings.Repeat("ab", 32)
	for in, want := range map[string]string{
		h: h, h + "#1,2,3,4": h + "#1,2,3,4", h + "#1,2,3,4~5,6,7,8": h + "#1,2,3,4", h + "~5,6,7,8": h,
	} {
		if got, err := parsePictureRef(in); err != nil || got.String() != want {
			t.Errorf("%s read as %s, %v", in[64:], got, err)
		}
	}
	// A crop that cannot be made out never reads as the whole picture.
	for _, bad := range []string{"#", "#1,2,3", "#1,2,0,4", "#-1,0,4,4", "#1,2,3,4,5", "#a,b,c,d", "#99999999999,0,1,1"} {
		if _, err := parsePictureRef(h + bad); !errors.Is(err, errBadCrop) {
			t.Errorf("%s: %v", bad, err)
		}
		if got := pictureRefs(h + bad); len(got) != 1 {
			t.Errorf("%s was dropped from its message", bad)
		}
	}
}

func TestRenderCropsThenScales(t *testing.T) {
	src := pngOf(t, mapPicture(400, 3000))
	out, mime, err := renderPicture(src, "image/png", image.Rect(37, 1201, 37+300, 1201+900), agentPixels, 0)
	if err != nil || mime != "image/png" {
		t.Fatal(mime, err)
	}
	img, _ := png.Decode(bytes.NewReader(out))
	if img.Bounds().Dx() != 300 || img.Bounds().Dy() != 900 {
		t.Fatalf("the area lost pixels: %v", img.Bounds())
	}
	for _, p := range []image.Point{{0, 0}, {299, 0}, {0, 899}, {299, 899}, {123, 456}} {
		if !near(img.At(p.X, p.Y), mapPixel(37+p.X, 1201+p.Y), 0) {
			t.Fatalf("%v is %v", p, img.At(p.X, p.Y))
		}
	}
	out, _, err = renderPicture(src, "image/png", image.Rect(0, 0, 400, 3000), 1500, 0)
	if w, h := picturePixels(out); err != nil || w != 200 || h != 1500 {
		t.Fatalf("scaled to %d×%d, %v", w, h, err)
	}
	if _, _, err := renderPicture(src, "image/png", image.Rect(200, 0, 401, 10), 0, 0); !errors.Is(err, errBadCrop) {
		t.Fatalf("a crop past the edge: %v", err)
	}
}

func TestRenderKeepsTransparencyAndColour(t *testing.T) {
	pic := mapPicture(80, 80)
	pic.SetNRGBA(30, 30, color.NRGBA{200, 0, 0, 0x40})
	src := pngOf(t, pic)
	extra := append(pngChunk("gAMA", "\x00\x00\xb1\x8f"), pngChunk("tEXt", "Comment\x00the original")...)
	src = append(append(append([]byte{}, src[:pngHead]...), extra...), src[pngHead:]...)
	out, _, err := renderPicture(src, "image/png", image.Rect(30, 30, 60, 60), 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	if got := img.At(0, 0); got != color.Color(color.NRGBA{200, 0, 0, 0x40}) {
		t.Fatalf("transparent pixel became %v", got)
	}
	if !bytes.Contains(out, []byte("gAMA")) || bytes.Contains(out, []byte("tEXt")) {
		t.Fatal("the colour was lost or a comment kept")
	}
}

func TestUprightTurnsEveryOrientation(t *testing.T) {
	// Four flat quarters as shown; each file stores them turned.
	shown := image.NewNRGBA(image.Rect(0, 0, 96, 64))
	quarter := func(x, y, w, h int) color.NRGBA {
		return []color.NRGBA{{220, 30, 30, 255}, {30, 200, 30, 255}, {30, 30, 220, 255}, {220, 220, 30, 255}}[x*2/w+y*2/h*2]
	}
	for y := range 64 {
		for x := range 96 {
			shown.SetNRGBA(x, y, quarter(x, y, 96, 64))
		}
	}
	undo := map[int]int{1: 1, 2: 2, 3: 3, 4: 4, 5: 5, 6: 8, 7: 7, 8: 6}
	for turn := 1; turn <= 8; turn++ {
		stored := image.Image(shown)
		if turn > 1 {
			stored = oriented(shown, undo[turn])
		}
		data := exifJPEG(t, stored, uint16(turn), []byte("PREVIEW"))
		out, err := upright(data, "image/jpeg")
		if err != nil {
			t.Fatal(err)
		}
		if turn > 1 && (jpegOrientation(out) != 1 || bytes.Contains(out, []byte("Exif"))) {
			t.Fatalf("orientation %d is still marked", turn)
		}
		img, err := jpeg.Decode(bytes.NewReader(out))
		if err != nil || img.Bounds().Dx() != 96 || img.Bounds().Dy() != 64 {
			t.Fatalf("orientation %d: %v %v", turn, img.Bounds(), err)
		}
		for _, p := range []image.Point{{10, 10}, {80, 10}, {10, 50}, {80, 50}} {
			if !near(img.At(p.X, p.Y), quarter(p.X, p.Y, 96, 64), 12) {
				t.Fatalf("orientation %d: %v is %v", turn, p, img.At(p.X, p.Y))
			}
		}
	}
}

func TestPictureView(t *testing.T) {
	src := pngOf(t, mapPicture(1000, 2000))
	for q, want := range map[string]image.Point{
		"thumb=1": {400, 800}, "area=500000": {500, 1000}, "crop=10,20,300,200": {300, 200}, "thumb=1&crop=0,0,1000,1000": {400, 400},
	} {
		v, _ := url.ParseQuery(q)
		crop, long, area, ok, err := pictureView(v)
		if !ok || err != nil {
			t.Fatal(q, err)
		}
		out, mime, err := renderedView("", "x", src, "image/png", crop, long, area)
		if err != nil {
			t.Fatal(q, err)
		}
		if w, h := picturePixels(out); (image.Point{w, h}) != want {
			t.Errorf("%s gave %d×%d %s, want %v", q, w, h, mime, want)
		}
	}
	for _, q := range []string{"crop=1", "area=-1", "area=x"} {
		v, _ := url.ParseQuery(q)
		if _, _, _, _, err := pictureView(v); err == nil {
			t.Errorf("%s was accepted", q)
		}
	}
}

// The whole of it: a turned photo with a preview inside is staged, cropped on
// one pad, seen on the other, sent. The agent gets the area alone.
func TestCroppedPictureReachesTheAgentAlone(t *testing.T) {
	f := newFakeT3(t)
	f.mode.Store("up")
	chat := clientLink(t, chatDDL, false)
	dev := clientLink(t, deviceDDL+"\n"+picturedMessageDDL, true)
	f.c.sync("chat", chat)
	ask := func(id, path string, body record) {
		t.Helper()
		dev.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('lab',?,?,1)", "request/"+id, encoded(record{"method": "POST", "path": path, "body": body}))
		f.c.sync("device", dev)
		f.c.sync("chat", chat)
	}
	shown := image.NewNRGBA(image.Rect(0, 0, 160, 320))
	secret, wanted := color.NRGBA{220, 20, 20, 255}, color.NRGBA{20, 40, 220, 255}
	for y := range 320 {
		for x := range 160 {
			c := secret
			if x >= 48 && x < 128 && y >= 200 && y < 296 {
				c = wanted
			}
			shown.SetNRGBA(x, y, c)
		}
	}
	photo := exifJPEG(t, oriented(shown, 8), 6, []byte("PREVIEW-OF-THE-WHOLE"))
	ask("img", "/v1/thread/attachment", record{"thread": "scratch", "data": base64.StdEncoding.EncodeToString(photo)})
	var stored struct{ Handle string }
	if json.Unmarshal([]byte(chat.scalar(t, "SELECT result FROM ack WHERE id='img'")), &stored) != nil || len(stored.Handle) != 64 {
		t.Fatal("picture was not kept: " + chat.scalar(t, "SELECT result FROM ack WHERE id='img'"))
	}
	if got := chat.scalar(t, "SELECT width || '×' || height || crop FROM picture"); got != "160×320" {
		t.Fatalf("kept as %s", got)
	}
	ask("crop", "/v1/thread/attachment/crop", record{"handle": stored.Handle, "crop": "52,204,70,88"})
	if got := chat.scalar(t, "SELECT crop FROM picture"); got != "52,204,70,88" {
		t.Fatalf("the other pad sees crop %q", got)
	}
	ref := stored.Handle + "#52,204,70,88"
	send := func(id, pictures string) string {
		dev.write(t, "INSERT INTO owner_message(id,thread_id,text,spoken,written_at,pictures) VALUES(?,'scratch',?,0,CAST(unixepoch('subsec')*1000 AS INTEGER),?)", id, id, pictures)
		f.c.sync("device", dev)
		f.c.sync("chat", chat)
		return chat.scalar(t, "SELECT refused FROM landing WHERE owner_message='"+id+"'")
	}
	if why := send("m1", ref); why != "" || f.images.Load() != 1 {
		t.Fatalf("refused %q after %d sends", why, f.images.Load())
	}
	f.thread.Lock()
	got, names := f.thread.uploaded[0], strings.Join(f.thread.names, " ")
	f.thread.Unlock()
	img, kind, err := image.Decode(bytes.NewReader(got))
	if err != nil || kind != "jpeg" || img.Bounds().Dx() != 70 || img.Bounds().Dy() != 88 {
		t.Fatalf("the agent got %s %v, %v", kind, img.Bounds(), err)
	}
	for y := range 88 {
		for x := range 70 {
			if !near(img.At(x, y), wanted, 14) {
				t.Fatalf("%d,%d is %v: outside the crop", x, y, img.At(x, y))
			}
		}
	}
	jpegSegments(got, func(marker byte, _, _ []byte) {
		if marker >= 0xe1 && marker <= 0xef || marker == 0xfe {
			t.Errorf("a %x segment was sent", marker)
		}
	})
	if !bytes.HasSuffix(got, []byte{0xff, 0xd9}) || bytes.Contains(got, []byte("PREVIEW")) || bytes.Contains(got[2:], []byte{0xff, 0xd8, 0xff}) {
		t.Error("something follows or hides in the sent picture")
	}
	if strings.Contains(names, stored.Handle) {
		t.Error("the agent was told the original's hash")
	}
	if strings.Contains(f.logged.String(), "52,204") {
		t.Error("the crop was logged")
	}
	waitUntil(t, "the sent message shows its crop", func() bool {
		f.c.sync("chat", chat)
		return strings.Contains(chat.scalar(t, "SELECT value FROM conversation"), `"`+ref+`"`)
	})
	// Sent, the whole picture is still here, past the time a draft's is kept.
	f.server.pictures.expire(f.server.pictureDir(), time.Now().Add(2*stagedPictureTTL))
	if _, _, err := readPicture(f.server.pictureDir(), stored.Handle); err != nil {
		t.Errorf("the original was not kept: %v", err)
	}
	// The same picture again, cropped otherwise; and a crop that cannot be.
	if why := send("m2", stored.Handle+"#0,0,160,100"); why != "" || f.images.Load() != 2 {
		t.Errorf("sent again: %q, %d", why, f.images.Load())
	}
	for id, bad := range map[string]string{"m3": "#100,0,100,100", "m4": "#nonsense"} {
		if why := send(id, stored.Handle+bad); why != badCrop || f.images.Load() != 2 {
			t.Errorf("%s: refused %q after %d sends", bad, why, f.images.Load())
		}
	}
}
