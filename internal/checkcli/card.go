package checkcli

import (
	_ "embed"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"slices"

	"github.com/witkitlab/witshield/internal/domain"
	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

const (
	defaultCardPath = "witshield-card.png"
	cardWidth       = 960
	cardHeight      = 600
)

//go:embed fonts/witshield-card.ttf
var cardFont []byte

//go:embed fonts/OFL.txt
var cardFontLicense string

type cardFinding struct {
	level string
	title string
}

type cardData struct {
	score       int
	sshFailures string
	partial     bool
	findings    []cardFinding
}

// newCardData keeps the shareable card separate from the terminal report.
// Only built-in Chinese titles and severity labels can leave the report here.
func newCardData(r domain.Report, stats SSHFailures, hideNumbers bool) cardData {
	summary := parseSummary(r)
	c := cardData{
		score:   r.Score,
		partial: summary.CompletedChecks < summary.Checks,
	}
	if stats.Available && stats.Total != nil && *stats.Total >= 0 {
		c.sshFailures = cardCount(*stats.Total, hideNumbers)
	}
	for _, finding := range Sorted(r.Findings) {
		title := "其他安全发现"
		if advice, known := catalog[finding.Title]; known {
			title = advice.Title
		}
		level, known := severityLabel[finding.Severity]
		if !known {
			level = severityLabel[domain.SeverityInfo]
		}
		cardItem := cardFinding{level: level, title: title}
		if slices.Contains(c.findings, cardItem) {
			continue
		}
		c.findings = append(c.findings, cardItem)
		if len(c.findings) == 3 {
			break
		}
	}
	return c
}

func cardCount(count int, hideNumbers bool) string {
	if !hideNumbers {
		return fmt.Sprintf("%s 次", formatCount(count))
	}
	switch {
	case count == 0:
		return "零次"
	case count < 10:
		return "少于十次"
	case count < 100:
		return "数十次"
	case count < 1000:
		return "数百次"
	default:
		return "千次及以上"
	}
}

func fillCardRect(dst *image.RGBA, rect image.Rectangle, fill color.Color) {
	draw.Draw(dst, rect, image.NewUniform(fill), image.Point{}, draw.Src)
}

func cardText(dst *image.RGBA, face font.Face, ink color.Color, x, y int, text string) {
	d := font.Drawer{
		Dst: dst, Src: image.NewUniform(ink), Face: face, Dot: fixed.P(x, y),
	}
	d.DrawString(text)
}

func renderCard(c cardData) (*image.RGBA, error) {
	typeface, err := opentype.Parse(cardFont)
	if err != nil {
		return nil, err
	}
	faces := make([]font.Face, 0, 4)
	for _, size := range []float64{19, 26, 36, 84} {
		face, err := opentype.NewFace(typeface, &opentype.FaceOptions{Size: size, DPI: 72})
		if err != nil {
			return nil, err
		}
		defer face.Close()
		faces = append(faces, face)
	}
	small, body, large, scoreFace := faces[0], faces[1], faces[2], faces[3]
	paper := color.RGBA{R: 240, G: 245, B: 246, A: 255}
	navy := color.RGBA{R: 20, G: 41, B: 50, A: 255}
	ink := color.RGBA{R: 22, G: 43, B: 51, A: 255}
	muted := color.RGBA{R: 67, G: 93, B: 99, A: 255}
	lightMuted := color.RGBA{R: 175, G: 204, B: 205, A: 255}
	teal := color.RGBA{R: 117, G: 225, B: 189, A: 255}
	img := image.NewRGBA(image.Rect(0, 0, cardWidth, cardHeight))
	fillCardRect(img, img.Bounds(), paper)
	fillCardRect(img, image.Rect(0, 0, cardWidth, 227), navy)
	fillCardRect(img, image.Rect(48, 35, 52, 65), teal)
	cardText(img, body, color.White, 66, 58, "服务器安全体检")
	cardText(img, small, lightMuted, 52, 105, "安全分")
	score := fmt.Sprint(c.score)
	cardText(img, scoreFace, teal, 48, 193, score)
	scoreEnd := 48 + font.MeasureString(scoreFace, score).Ceil()
	cardText(img, small, lightMuted, scoreEnd+12, 185, "/ 100")
	cardText(img, small, lightMuted, 320, 105, "等级")
	cardText(img, large, color.White, 319, 170, Grade(c.score))
	if c.sshFailures != "" {
		fillCardRect(img, image.Rect(554, 89, 555, 188), muted)
		cardText(img, small, lightMuted, 596, 105, "24 小时 SSH 登录失败")
		cardText(img, large, color.White, 595, 170, c.sshFailures)
	}
	cardText(img, body, ink, 48, 281, "优先处理")
	if c.partial {
		hint := "部分检查未完成"
		cardText(img, small, muted, 912-font.MeasureString(small, hint).Ceil(), 279, hint)
	}
	if len(c.findings) == 0 {
		cardText(img, body, muted, 48, 350, "已完成的检查未发现异常")
	}
	for i, finding := range c.findings {
		y := 306 + i*63
		fillCardRect(img, image.Rect(48, y, 912, y+53), color.White)
		fillCardRect(img, image.Rect(61, y+13, 122, y+41), paper)
		cardText(img, small, muted, 72, y+34, finding.level)
		cardText(img, body, ink, 144, y+35, finding.title)
	}
	fillCardRect(img, image.Rect(48, 530, 912, 531), color.RGBA{R: 204, G: 218, B: 219, A: 255})
	cardText(img, small, muted, 48, 569, "妙计巡御 · github.com/witkitlab/witshield")
	return img, nil
}

func writeCard(path string, c cardData) error {
	img, err := renderCard(c)
	if err != nil {
		return err
	}
	out, err := os.CreateTemp(filepath.Dir(path), ".witshield-card-*.png")
	if err != nil {
		return err
	}
	defer os.Remove(out.Name())
	encodeErr := png.Encode(out, img)
	closeErr := out.Close()
	if encodeErr != nil {
		return encodeErr
	}
	if closeErr != nil {
		return closeErr
	}
	// Link the completed PNG into place only if the destination is absent.
	err = os.Link(out.Name(), path)
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("目标已存在，请用 --card-out 选择新路径：%w", err)
	}
	return err
}
