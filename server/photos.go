package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"time"

	"github.com/gen2brain/webp"
	"golang.org/x/image/draw"
)

const (
	maxUploadBytes  = 25 << 20
	maxUploadPixels = 50_000_000 // the decode of a 50 MP photo needs about 200 MB
	srcMaxSide      = 3000
)

var photoWidths = []int{3000, 1600, 800, 400}

var (
	ErrUnsupportedImage   = errors.New("unsupported image")
	ErrImageTooBig        = errors.New("image file too big")
	ErrImageTooManyPixels = errors.New("image has too many pixels")
)

// Crop is a rectangle in fractions (0..1) of the rotated image.
type Crop struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

type Photo struct {
	ID, PageID int64
	Role       string
	Position   int
	Rotation   int
	Crop       *Crop
	UpdatedAt  int64
	DeletedAt  *time.Time
}

// decodeUpload checks size and pixel count before it decodes, and returns an upright image of at most 3000 px per side.
func decodeUpload(r io.Reader, maxBytes int64, maxPixels int64) (image.Image, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, ErrImageTooBig
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, ErrUnsupportedImage
	}
	if int64(cfg.Width)*int64(cfg.Height) > maxPixels {
		return nil, ErrImageTooManyPixels
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, ErrUnsupportedImage
	}
	o := 1
	if format == "jpeg" {
		o = exifOrientation(data)
	}
	return orient(fitWithin(toNRGBA(img), srcMaxSide), o), nil
}

func toNRGBA(img image.Image) *image.NRGBA {
	if n, ok := img.(*image.NRGBA); ok && n.Rect.Min == (image.Point{}) {
		return n
	}
	b := img.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(dst, dst.Bounds(), img, b.Min, draw.Src)
	return dst
}

func fitWithin(img *image.NRGBA, side int) *image.NRGBA {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	if w <= side && h <= side {
		return img
	}
	scale := float64(side) / float64(max(w, h))
	return resize(img, max(1, int(math.Round(float64(w)*scale))), max(1, int(math.Round(float64(h)*scale))))
}

func resize(img *image.NRGBA, w, h int) *image.NRGBA {
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.CatmullRom.Scale(dst, dst.Bounds(), img, img.Bounds(), draw.Src, nil)
	return dst
}

// orient applies an EXIF orientation (1..8). 6 turns the stored image 90 degrees clockwise.
func orient(img *image.NRGBA, o int) *image.NRGBA {
	if o < 2 || o > 8 {
		return img
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	dw, dh := w, h
	if o >= 5 {
		dw, dh = h, w
	}
	dst := image.NewNRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var nx, ny int
			switch o {
			case 2:
				nx, ny = w-1-x, y
			case 3:
				nx, ny = w-1-x, h-1-y
			case 4:
				nx, ny = x, h-1-y
			case 5:
				nx, ny = y, x
			case 6:
				nx, ny = h-1-y, x
			case 7:
				nx, ny = h-1-y, w-1-x
			case 8:
				nx, ny = y, w-1-x
			}
			dst.SetNRGBA(nx, ny, img.NRGBAAt(x, y))
		}
	}
	return dst
}

// exifOrientation reads tag 0x0112 from the first APP1 segment of a JPEG. It returns 1 when absent or malformed.
func exifOrientation(b []byte) int {
	if len(b) < 4 || b[0] != 0xFF || b[1] != 0xD8 {
		return 1
	}
	i := 2
	for i+4 <= len(b) && b[i] == 0xFF {
		marker := b[i+1]
		if marker == 0xDA || marker == 0xD9 {
			return 1
		}
		size := int(binary.BigEndian.Uint16(b[i+2 : i+4]))
		if size < 2 || i+2+size > len(b) {
			return 1
		}
		seg := b[i+4 : i+2+size]
		if marker == 0xE1 && len(seg) > 14 && string(seg[:6]) == "Exif\x00\x00" {
			return tiffOrientation(seg[6:])
		}
		i += 2 + size
	}
	return 1
}

func tiffOrientation(t []byte) int {
	if len(t) < 8 {
		return 1
	}
	var bo binary.ByteOrder
	switch string(t[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return 1
	}
	off := int(bo.Uint32(t[4:8]))
	if off < 8 || off+2 > len(t) {
		return 1
	}
	n := int(bo.Uint16(t[off : off+2]))
	for e := 0; e < n; e++ {
		p := off + 2 + e*12
		if p+12 > len(t) {
			return 1
		}
		if bo.Uint16(t[p:p+2]) == 0x0112 {
			if v := int(bo.Uint16(t[p+8 : p+10])); v >= 1 && v <= 8 {
				return v
			}
			return 1
		}
	}
	return 1
}

func encodeWebP(img image.Image, quality int) ([]byte, error) {
	var buf bytes.Buffer
	if err := webp.Encode(&buf, img, webp.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

var rotationOrientation = map[int]int{0: 1, 90: 6, 180: 3, 270: 8}

func validCrop(c *Crop) error {
	if c == nil {
		return nil
	}
	const eps = 1e-6
	if c.X < 0 || c.Y < 0 || c.W < 0.01 || c.H < 0.01 || c.X+c.W > 1+eps || c.Y+c.H > 1+eps {
		return invalid("invalid crop")
	}
	return nil
}

// renderVersions rotates, then crops, then encodes one WebP per width. It never upscales.
func renderVersions(src image.Image, rotation int, crop *Crop) (map[int][]byte, error) {
	o, ok := rotationOrientation[rotation]
	if !ok {
		return nil, invalid("rotation must be 0, 90, 180 or 270")
	}
	if err := validCrop(crop); err != nil {
		return nil, err
	}
	img := orient(toNRGBA(src), o)
	if crop != nil {
		w, h := img.Bounds().Dx(), img.Bounds().Dy()
		r := image.Rect(
			int(math.Round(crop.X*float64(w))), int(math.Round(crop.Y*float64(h))),
			int(math.Round((crop.X+crop.W)*float64(w))), int(math.Round((crop.Y+crop.H)*float64(h)))).Intersect(img.Bounds())
		if r.Dx() < 1 || r.Dy() < 1 {
			return nil, invalid("invalid crop")
		}
		img = toNRGBA(img.SubImage(r))
	}
	cw, ch := img.Bounds().Dx(), img.Bounds().Dy()
	sizes := map[int]bool{min(cw, srcMaxSide): true}
	for _, w := range photoWidths {
		if float64(w) < 0.95*float64(cw) { // a version within 5% of the full width adds nothing
			sizes[w] = true
		}
	}
	out := map[int][]byte{}
	for w := range sizes {
		scaled := img
		if w != cw {
			scaled = resize(img, w, max(1, int(math.Round(float64(ch)*float64(w)/float64(cw)))))
		}
		data, err := encodeWebP(scaled, 82)
		if err != nil {
			return nil, err
		}
		out[w] = data
	}
	return out, nil
}

func randHex() string {
	b := make([]byte, 4)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Store) photo(ctx context.Context, id int64) (Photo, error) {
	var p Photo
	var crop sql.NullString
	var deleted sql.NullInt64
	err := s.db.QueryRowContext(ctx,
		`SELECT id, page_id, role, position, rotation, crop_json, updated_at, deleted_at FROM photos WHERE id = $1`, id).
		Scan(&p.ID, &p.PageID, &p.Role, &p.Position, &p.Rotation, &crop, &p.UpdatedAt, &deleted)
	if errors.Is(err, sql.ErrNoRows) {
		return Photo{}, ErrNotFound
	}
	if err != nil {
		return Photo{}, err
	}
	if crop.Valid {
		p.Crop = &Crop{}
		if err := json.Unmarshal([]byte(crop.String), p.Crop); err != nil {
			return Photo{}, err
		}
	}
	if deleted.Valid {
		t := time.Unix(deleted.Int64, 0)
		p.DeletedAt = &t
	}
	return p, nil
}

func webpHeight(data []byte) int {
	cfg, err := webp.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return 0
	}
	return cfg.Height
}

// addPhoto stores the upright source and the derived versions. Encoding runs before the transaction:
// the database has one connection.
func (s *Store) addPhoto(ctx context.Context, pageID int64, role string, r io.Reader) (Photo, error) {
	if role != "gallery" && role != "custom" {
		return Photo{}, invalid("invalid photo role")
	}
	if pg, err := s.page(ctx, pageID); err != nil {
		return Photo{}, err
	} else if pg.DeletedAt != nil {
		return Photo{}, ErrNotFound
	}
	img, err := decodeUpload(r, maxUploadBytes, maxUploadPixels)
	if err != nil {
		return Photo{}, err
	}
	srcData, err := encodeWebP(img, 90)
	if err != nil {
		return Photo{}, err
	}
	versions, err := renderVersions(img, 0, nil)
	if err != nil {
		return Photo{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Photo{}, err
	}
	defer tx.Rollback()
	var pos int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM photos WHERE page_id = $1 AND role = $2 AND deleted_at IS NULL`, pageID, role).Scan(&pos); err != nil {
		return Photo{}, err
	}
	now := s.now().Unix()
	var id int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO photos(page_id, role, position, updated_at) VALUES ($1, $2, $3, $4) RETURNING id`, pageID, role, pos, now).Scan(&id); err != nil {
		return Photo{}, err
	}
	if err := s.putFile(ctx, tx, id, 0, img.Bounds().Dy(), srcData); err != nil {
		return Photo{}, err
	}
	for w, data := range versions {
		if err := s.putFile(ctx, tx, id, w, webpHeight(data), data); err != nil {
			return Photo{}, err
		}
	}
	if err := s.touch(ctx, tx, pageID); err != nil {
		return Photo{}, err
	}
	if err := tx.Commit(); err != nil {
		return Photo{}, err
	}
	return s.photo(ctx, id)
}

// updatePhoto re-renders the derived versions from the source and replaces the old ones.
func (s *Store) updatePhoto(ctx context.Context, id int64, rotation int, crop *Crop) error {
	p, err := s.photo(ctx, id)
	if err != nil {
		return err
	}
	if p.DeletedAt != nil {
		return ErrNotFound
	}
	srcData, err := s.sourceData(ctx, id)
	if err != nil {
		return err
	}
	src, err := webp.Decode(bytes.NewReader(srcData))
	if err != nil {
		return err
	}
	versions, err := renderVersions(src, rotation, crop)
	if err != nil {
		return err
	}
	var cropJSON any
	if crop != nil {
		b, _ := json.Marshal(crop)
		cropJSON = string(b)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM files WHERE photo_id = $1 AND width > 0`, id); err != nil {
		return err
	}
	for w, data := range versions {
		if err := s.putFile(ctx, tx, id, w, webpHeight(data), data); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE photos SET rotation = $1, crop_json = $2, updated_at = $3 WHERE id = $4`,
		rotation, cropJSON, s.now().Unix(), id); err != nil {
		return err
	}
	if err := s.touch(ctx, tx, p.PageID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return nil
}

// reorderPhotos orders the gallery photos of a page. Custom photos are not part of the order.
func (s *Store) reorderPhotos(ctx context.Context, pageID int64, ids []int64) error {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id FROM photos WHERE page_id = $1 AND role = 'gallery' AND deleted_at IS NULL`, pageID)
	if err != nil {
		return err
	}
	have := map[int64]bool{}
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		have[id] = true
	}
	rows.Close()
	if len(ids) != len(have) {
		return invalid("photo order must list every photo of the page")
	}
	for _, id := range ids {
		if !have[id] {
			return invalid("photo order has an unknown or repeated photo")
		}
		delete(have, id)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i, id := range ids {
		if _, err := tx.ExecContext(ctx, `UPDATE photos SET position = $1 WHERE id = $2`, i, id); err != nil {
			return err
		}
	}
	if err := s.touch(ctx, tx, pageID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) setCover(ctx context.Context, pageID, photoID int64) error {
	p, err := s.photo(ctx, photoID)
	if err != nil {
		return err
	}
	if p.PageID != pageID || p.DeletedAt != nil {
		return invalid("the cover must be a photo of the page")
	}
	_, err = s.db.ExecContext(ctx, `UPDATE pages SET cover_photo_id = $1, updated_at = $2 WHERE id = $3`, photoID, s.now().Unix(), pageID)
	return err
}
