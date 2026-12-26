package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"mime"
	"net/http"
	"os/exec"
	"strings"
	"time"
)

const (
	stashMaxBytes  = 8 << 20
	stashMaxPixels = 4096 * 2160
)

// A single slot covers the upload and decode too, not just the child process.
var stashSlot = make(chan struct{}, 1)

func (s *server) scanStash(w http.ResponseWriter, r *http.Request, id string) {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "image/png" && media != "image/jpeg" {
		fail(w, 415, "Выбери снимок в PNG или JPEG.")
		return
	}
	if r.ContentLength > stashMaxBytes {
		fail(w, 413, "Снимок больше 8 МБ. Обрежь до сетки схрона.")
		return
	}
	select {
	case stashSlot <- struct{}{}:
		defer func() { <-stashSlot }()
	default:
		fail(w, 429, "Штаб уже разбирает снимок. Попробуй через полминуты.")
		return
	}
	if !s.idx.current.Load().usable(time.Now()) {
		fail(w, 503, "Справочник предметов пока недоступен.")
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, stashMaxBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			fail(w, 413, "Снимок больше 8 МБ. Обрежь до сетки схрона.")
		} else {
			fail(w, 400, "Не удалось загрузить снимок.")
		}
		return
	}
	pic, err := stashDecode(raw, media)
	if err != nil {
		fail(w, 422, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
	defer cancel()
	tsv, err := stashOCR(ctx, pic)
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			fail(w, 504, "Не успел разобрать снимок. Пришли меньший фрагмент.")
		} else if ctx.Err() == nil {
			fail(w, 503, err.Error())
		}
		return
	}
	// Use the latest published state. Never hold a game lock during OCR.
	s.mu.RLock()
	players, guides := s.state.Players, s.cat.Guides
	s.mu.RUnlock()
	snap := s.idx.current.Load()
	if !snap.usable(time.Now()) {
		fail(w, 503, "Справочник предметов пока недоступен.")
		return
	}
	respond(w, 200, stashMatch(tsv, snap, players, guides, id))
}

func stashDecode(raw []byte, media string) (image.Image, error) {
	config, decode := png.DecodeConfig, png.Decode
	if media == "image/jpeg" {
		config, decode = jpeg.DecodeConfig, jpeg.Decode
	}
	invalid := errors.New("Не читается снимок. Нужен PNG или JPEG без повреждений.")
	cfg, err := config(bytes.NewReader(raw))
	if err != nil {
		return nil, invalid
	}
	// Bound both axes before multiplication or allocation, even for tiny compressed files.
	if cfg.Width > 5120 || cfg.Height > 5120 || cfg.Width*cfg.Height > stashMaxPixels {
		return nil, errors.New("Слишком большой кадр. Обрежь снимок до сетки схрона (до 4096 × 2160).")
	}
	pic, err := decode(bytes.NewReader(raw))
	if err != nil {
		return nil, invalid
	}
	return pic, nil
}

// Inventory names are cool grey with a dark outline and repeat at the grid
// pitch. Measure that pitch from the image: crops, UI scale and container
// offsets vary. A single name or a non-grid capture uses the general reader.
func stashGrid(pic image.Image) []byte {
	b := pic.Bounds()
	w, h := b.Dx(), b.Dy()
	if h < 120 || w < 40 {
		return nil
	}
	ink := make([]byte, w*h)
	sums := make([]int, h)
	total := 0
	row := image.NewRGBA(image.Rect(0, 0, w, 1))
	for y := range h {
		draw.Draw(row, row.Rect, pic, image.Pt(b.Min.X, b.Min.Y+y), draw.Src)
		for x := range w {
			i := 4 * x
			g := int(row.Pix[i+1])
			if g < 55 || g > 210 {
				continue
			}
			// Compare ratios rather than exact colours to retain antialiased edges.
			red, blue := int(row.Pix[i])*32-30*g, int(row.Pix[i+2])*32-33*g
			if red < -120 || red > 120 || blue < -104 || blue > 104 {
				continue
			}
			ink[y*w+x] = byte(g)
			if g > 104 {
				sums[y]++
				total++
			}
		}
	}
	if total < 140 {
		return nil
	}
	// Fold all rows modulo each plausible pitch and find the strongest
	// eleven-pixel baseline band. Do not select a single bright menu title.
	best, step, offset := 0, 0, 0
	for pitch := 42; pitch <= min(140, h/2); pitch++ {
		var hist [140]int
		for y, n := range sums {
			hist[y%pitch] += n
		}
		score := 0
		for _, n := range hist[:10] {
			score += n
		}
		for i := range pitch {
			score += hist[(i+10)%pitch]
			if score > best {
				best, step, offset = score, pitch, (i+5)%pitch
			}
			score -= hist[i]
		}
	}
	if best*5 < total*2 {
		return nil
	}
	var centers []int
	for y := offset; y < h; y += step {
		count := 0
		for _, n := range sums[max(0, y-6):min(h, y+7)] {
			count += n
		}
		if count >= 70 {
			centers = append(centers, y)
		}
	}
	if len(centers) < 2 {
		return nil
	}

	// Pack just the text strips with white gutters. Sending all the item
	// graphics to sparse OCR wastes most of its CPU time on icons.
	const band = 36
	scale := 3
	for scale > 1 && w*len(centers)*band*scale*scale > stashMaxPixels {
		scale--
	}
	header := fmt.Sprintf("P5\n%d %d\n255\n", w*scale, len(centers)*band*scale)
	out := make([]byte, len(header)+w*len(centers)*band*scale*scale)
	copy(out, header)
	for i := range out[len(header):] {
		out[len(header)+i] = 255
	}
	for i, center := range centers {
		for y := max(0, center-8); y < min(h, center+10); y++ {
			pos := len(header) + ((i*band+band/2+y-center)*scale)*w*scale
			for x, g := range ink[y*w : (y+1)*w] {
				if g == 0 {
					continue
				}
				v := byte(max(0, min(255, 324-int(g)*7/4)))
				for dx := range scale {
					out[pos+x*scale+dx] = v
				}
			}
			for j := 1; j < scale; j++ {
				copy(out[pos+j*w*scale:], out[pos:pos+w*scale])
			}
		}
	}
	return out
}

// Game labels are small and light on dark cells. Suppress shadows, invert and
// enlarge small captures without inflating a full 4K frame. PGM avoids another
// compressor and feeds only decoded pixels to the OCR process, never file metadata.
func stashPGM(pic image.Image) []byte {
	b := pic.Bounds()
	w, h := b.Dx(), b.Dy()
	scale := 1
	if w*h <= stashMaxPixels/9 {
		scale = 3
	} else if w*h <= stashMaxPixels/4 {
		scale = 2
	}
	header := fmt.Sprintf("P5\n%d %d\n255\n", w*scale, h*scale)
	out := make([]byte, len(header)+w*h*scale*scale)
	pos := copy(out, header)
	row := image.NewRGBA(image.Rect(0, 0, w, 1))
	for y := b.Min.Y; y < b.Max.Y; y++ {
		draw.Draw(row, row.Rect, pic, image.Pt(b.Min.X, y), draw.Src)
		start := pos
		for i := 0; i < w*4; i += 4 {
			light := (int(row.Pix[i]) + 2*int(row.Pix[i+1]) + int(row.Pix[i+2])) / 4
			v := byte(max(0, min(255, (222-light)*2)))
			for range scale {
				out[pos] = v
				pos++
			}
		}
		for k := 1; k < scale; k++ {
			pos += copy(out[pos:], out[start:start+w*scale])
		}
	}
	return out
}

type stashOutput struct {
	data strings.Builder
	max  int
}

func (o *stashOutput) Write(p []byte) (int, error) {
	if len(p) > o.max-o.data.Len() {
		return 0, errors.New("OCR output limit")
	}
	return o.data.Write(p)
}

func stashOCR(ctx context.Context, pic image.Image) (string, error) {
	cmd := exec.CommandContext(ctx, "tesseract", "stdin", "stdout", "-l", "rus+eng", "--dpi", "300", "--psm", "11", "tsv")
	if cmd.Err != nil {
		return "", errors.New("На сервере штаба не установлен Tesseract.")
	}
	cmd.Env = append(cmd.Environ(), "OMP_THREAD_LIMIT=1")
	pgm := stashGrid(pic)
	if pgm == nil {
		pgm = stashPGM(pic)
	}
	cmd.Stdin = bytes.NewReader(pgm)
	out, log := stashOutput{max: 512 << 10}, stashOutput{max: 16 << 10}
	cmd.Stdout, cmd.Stderr = &out, &log
	err := cmd.Run()
	// Tesseract can return success when only one of the requested models loaded.
	if strings.Contains(log.data.String(), "Failed loading language") || strings.Contains(log.data.String(), "Error opening data file") {
		return "", errors.New("Штабу нужны языковые пакеты Tesseract: rus и eng.")
	}
	if err != nil || !strings.HasPrefix(out.data.String(), "level\tpage_num\t") {
		return "", errors.New("Штаб не смог прочитать подписи. Попробуй меньший фрагмент в PNG.")
	}
	return out.data.String(), nil
}
