package main

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gen2brain/webp"
)

var (
	red   = color.NRGBA{220, 20, 20, 255}
	white = color.NRGBA{255, 255, 255, 255}
	blue  = color.NRGBA{20, 20, 220, 255}
)

func fill(img *image.NRGBA, r image.Rectangle, c color.NRGBA) {
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
}

func jpegBytes(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// withOrientation inserts an EXIF APP1 segment with the orientation tag after the JPEG start marker.
func withOrientation(jpg []byte, o uint16) []byte {
	var tiff bytes.Buffer
	tiff.WriteString("MM")
	binary.Write(&tiff, binary.BigEndian, uint16(42))
	binary.Write(&tiff, binary.BigEndian, uint32(8))
	binary.Write(&tiff, binary.BigEndian, uint16(1))
	binary.Write(&tiff, binary.BigEndian, uint16(0x0112))
	binary.Write(&tiff, binary.BigEndian, uint16(3))
	binary.Write(&tiff, binary.BigEndian, uint32(1))
	binary.Write(&tiff, binary.BigEndian, o)
	binary.Write(&tiff, binary.BigEndian, uint16(0))
	binary.Write(&tiff, binary.BigEndian, uint32(0))
	payload := append([]byte("Exif\x00\x00"), tiff.Bytes()...)
	seg := []byte{0xFF, 0xE1, 0, 0}
	binary.BigEndian.PutUint16(seg[2:], uint16(len(payload)+2))
	seg = append(seg, payload...)
	return append(append(append([]byte{}, jpg[:2]...), seg...), jpg[2:]...)
}

// pngHeaderOnly is a PNG that declares w x h pixels and has no pixel data.
func pngHeaderOnly(w, h uint32) []byte {
	var ihdr bytes.Buffer
	binary.Write(&ihdr, binary.BigEndian, w)
	binary.Write(&ihdr, binary.BigEndian, h)
	ihdr.Write([]byte{8, 0, 0, 0, 0})
	chunk := []byte("IHDR")
	chunk = append(chunk, ihdr.Bytes()...)
	var out bytes.Buffer
	out.Write([]byte("\x89PNG\r\n\x1a\n"))
	binary.Write(&out, binary.BigEndian, uint32(ihdr.Len()))
	out.Write(chunk)
	binary.Write(&out, binary.BigEndian, crc32.ChecksumIEEE(chunk))
	return out.Bytes()
}

func isRed(c color.Color) bool {
	r, g, b, _ := c.RGBA()
	return r>>8 > 180 && g>>8 < 90 && b>>8 < 90
}

func isWhite(c color.Color) bool {
	r, g, b, _ := c.RGBA()
	return r>>8 > 200 && g>>8 > 200 && b>>8 > 200
}

func TestOrientation6IsUpright(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 48, 32))
	fill(img, img.Bounds(), white)
	fill(img, image.Rect(0, 0, 16, 16), red) // top-left marker
	data := withOrientation(jpegBytes(t, img), 6)
	got, err := decodeUpload(bytes.NewReader(data), 25<<20, 50_000_000)
	if err != nil {
		t.Fatal(err)
	}
	if b := got.Bounds(); b.Dx() != 32 || b.Dy() != 48 {
		t.Fatalf("size %v", b)
	}
	// Rotated 90 degrees clockwise, the marker is top-right.
	if !isRed(got.At(28, 4)) || !isWhite(got.At(4, 4)) {
		t.Fatalf("marker not top-right: %v %v", got.At(28, 4), got.At(4, 4))
	}
}

func TestOrientation8IsUpright(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 48, 32))
	fill(img, img.Bounds(), white)
	fill(img, image.Rect(0, 0, 16, 16), red)
	got, err := decodeUpload(bytes.NewReader(withOrientation(jpegBytes(t, img), 8)), 25<<20, 50_000_000)
	if err != nil {
		t.Fatal(err)
	}
	// Rotated 90 degrees counter-clockwise, the marker is bottom-left.
	if !isRed(got.At(4, 44)) || !isWhite(got.At(28, 4)) {
		t.Fatalf("marker not bottom-left: %v %v", got.At(4, 44), got.At(28, 4))
	}
}

func TestOutputHasNoExif(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 48, 32))
	fill(img, img.Bounds(), white)
	src, err := decodeUpload(bytes.NewReader(withOrientation(jpegBytes(t, img), 6)), 25<<20, 50_000_000)
	if err != nil {
		t.Fatal(err)
	}
	versions, err := renderVersions(src, 0, nil)
	if err != nil || len(versions) == 0 {
		t.Fatalf("%v %d", err, len(versions))
	}
	for w, data := range versions {
		if bytes.Contains(data, []byte("EXIF")) || bytes.Contains(data, []byte("Exif")) || bytes.Contains(data, []byte("XMP ")) {
			t.Fatalf("version %d has metadata", w)
		}
	}
}

func TestRejectsHugePixels(t *testing.T) {
	_, err := decodeUpload(bytes.NewReader(pngHeaderOnly(10000, 10000)), 25<<20, 50_000_000)
	if err != ErrImageTooManyPixels {
		t.Fatalf("got %v", err)
	}
}

func TestRejectsOverMaxBytes(t *testing.T) {
	_, err := decodeUpload(bytes.NewReader(make([]byte, 2048)), 1024, 50_000_000)
	if err != ErrImageTooBig {
		t.Fatalf("got %v", err)
	}
}

func TestRejectsUnsupported(t *testing.T) {
	_, err := decodeUpload(strings.NewReader("GIF89a not really"), 1<<20, 50_000_000)
	if err != ErrUnsupportedImage {
		t.Fatalf("got %v", err)
	}
}

func TestCropAndRotateOrder(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 40, 20))
	fill(img, image.Rect(0, 0, 20, 20), red)
	fill(img, image.Rect(20, 0, 40, 20), blue)
	// Rotated 90 degrees clockwise the red half is the top half. A crop of the top half is all red.
	versions, err := renderVersions(img, 90, &Crop{X: 0, Y: 0, W: 1, H: 0.5})
	if err != nil {
		t.Fatal(err)
	}
	out, err := webp.Decode(bytes.NewReader(versions[20]))
	if err != nil {
		t.Fatalf("keys %v: %v", keysOf(versions), err)
	}
	if b := out.Bounds(); b.Dx() != 20 || b.Dy() != 20 {
		t.Fatalf("size %v", b)
	}
	if !isRed(out.At(2, 2)) || !isRed(out.At(17, 17)) {
		t.Fatalf("not red: %v %v", out.At(2, 2), out.At(17, 17))
	}
}

func keysOf(m map[int][]byte) []int {
	var out []int
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestRenderNeverUpscales(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 500, 300))
	versions, err := renderVersions(img, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	for w := range versions {
		if w > 500 {
			t.Fatalf("upscaled to %d", w)
		}
	}
	if _, ok := versions[500]; !ok {
		t.Fatalf("native width missing: %v", keysOf(versions))
	}
	if _, ok := versions[400]; !ok {
		t.Fatalf("400 missing: %v", keysOf(versions))
	}
}

func TestRenderRejectsBadRotationAndCrop(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 100, 100))
	if _, err := renderVersions(img, 45, nil); err == nil {
		t.Fatal("want error for rotation 45")
	}
	for _, c := range []Crop{{X: -0.1, Y: 0, W: 1, H: 1}, {X: 0.5, Y: 0, W: 0.8, H: 1}, {X: 0, Y: 0, W: 0, H: 1}} {
		if _, err := renderVersions(img, 0, &c); err == nil {
			t.Fatalf("want error for crop %+v", c)
		}
	}
}

func uploadTestPhoto(t *testing.T, s *Store, pageID int64, role string) Photo {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 1000, 600))
	fill(img, img.Bounds(), white)
	p, err := s.addPhoto(bg, pageID, role, bytes.NewReader(jpegBytes(t, img)))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAddPhotoStoresSourceAndVersions(t *testing.T) {
	s := newTestStore(t)
	page := mk(t, s, 1, "werk", "P")
	p := uploadTestPhoto(t, s, page.ID, "gallery")
	rows, err := s.db.Query(`SELECT path, width, state FROM files WHERE photo_id = ?`, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	widths := map[int]bool{}
	for rows.Next() {
		var path, state string
		var w int
		rows.Scan(&path, &w, &state)
		if state != "ready" {
			t.Fatalf("%s is %s", path, state)
		}
		if _, err := os.Stat(filepath.Join(s.files.root, path)); err != nil {
			t.Fatalf("file missing: %v", err)
		}
		widths[w] = true
	}
	for _, w := range []int{0, 400, 800, 1000} {
		if !widths[w] {
			t.Fatalf("width %d missing: %v", w, widths)
		}
	}
	path, err := s.photoFile(bg, p.ID, 700)
	if err != nil || !strings.Contains(path, "photos/") {
		t.Fatalf("photoFile: %q %v", path, err)
	}
}

func TestPhotoFilePicksSmallestSufficientWidth(t *testing.T) {
	s := newTestStore(t)
	page := mk(t, s, 1, "werk", "P")
	p := uploadTestPhoto(t, s, page.ID, "gallery")
	var want string
	s.db.QueryRow(`SELECT path FROM files WHERE photo_id = ? AND width = 800`, p.ID).Scan(&want)
	if got, _ := s.photoFile(bg, p.ID, 500); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	var biggest string
	s.db.QueryRow(`SELECT path FROM files WHERE photo_id = ? AND width = 1000`, p.ID).Scan(&biggest)
	if got, _ := s.photoFile(bg, p.ID, 5000); got != biggest {
		t.Fatalf("got %q want %q", got, biggest)
	}
}

func TestUpdatePhotoReplacesDerivedFiles(t *testing.T) {
	s := newTestStore(t)
	page := mk(t, s, 1, "werk", "P")
	p := uploadTestPhoto(t, s, page.ID, "gallery")
	var old []string
	rows, _ := s.db.Query(`SELECT path FROM files WHERE photo_id = ? AND width > 0`, p.ID)
	for rows.Next() {
		var path string
		rows.Scan(&path)
		old = append(old, path)
	}
	rows.Close()
	if err := s.updatePhoto(bg, p.ID, 90, &Crop{X: 0, Y: 0, W: 0.5, H: 1}); err != nil {
		t.Fatal(err)
	}
	for _, path := range old {
		if _, err := os.Stat(filepath.Join(s.files.root, path)); !os.IsNotExist(err) {
			t.Fatalf("old derived file %s still exists", path)
		}
		if _, ok := fileState(t, s, path); ok {
			t.Fatalf("old derived row %s still exists", path)
		}
	}
	// no row without a file, no file without a ready row
	frows, _ := s.db.Query(`SELECT path, state FROM files`)
	defer frows.Close()
	for frows.Next() {
		var path, state string
		frows.Scan(&path, &state)
		if state != "ready" {
			t.Fatalf("%s is %s", path, state)
		}
		if _, err := os.Stat(filepath.Join(s.files.root, path)); err != nil {
			t.Fatalf("ready row without file: %v", err)
		}
	}
	var rot int
	s.db.QueryRow(`SELECT rotation FROM photos WHERE id = ?`, p.ID).Scan(&rot)
	if rot != 90 {
		t.Fatalf("rotation %d", rot)
	}
}

func TestReorderPhotosAndCover(t *testing.T) {
	s := newTestStore(t)
	page := mk(t, s, 1, "werk", "P")
	a := uploadTestPhoto(t, s, page.ID, "gallery")
	b := uploadTestPhoto(t, s, page.ID, "gallery")
	other := mk(t, s, 1, "werk", "Q")
	c := uploadTestPhoto(t, s, other.ID, "gallery")
	if err := s.reorderPhotos(bg, page.ID, []int64{b.ID, a.ID}); err != nil {
		t.Fatal(err)
	}
	if err := s.reorderPhotos(bg, page.ID, []int64{b.ID, c.ID}); err == nil {
		t.Fatal("want error for a photo of another page")
	}
	if err := s.setCover(bg, page.ID, c.ID); err == nil {
		t.Fatal("want error: cover must belong to the page")
	}
	if err := s.setCover(bg, page.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	got, _ := s.page(bg, page.ID)
	if got.CoverPhotoID == nil || *got.CoverPhotoID != b.ID {
		t.Fatalf("cover %v", got.CoverPhotoID)
	}
}

func TestCustomPhotoNotInGalleryOrder(t *testing.T) {
	s := newTestStore(t)
	page := mk(t, s, 1, "werk", "P")
	a := uploadTestPhoto(t, s, page.ID, "gallery")
	uploadTestPhoto(t, s, page.ID, "custom")
	if err := s.reorderPhotos(bg, page.ID, []int64{a.ID}); err != nil {
		t.Fatalf("gallery order must ignore custom photos: %v", err)
	}
}
