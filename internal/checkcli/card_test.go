package checkcli

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/witkitlab/witshield/internal/domain"
	"golang.org/x/image/font/opentype"
)

func TestCardDataKeepsOnlyShareableFields(t *testing.T) {
	total, unique := 384, 100
	stats := SSHFailures{
		Available: true, Total: &total, UniqueIPs: &unique, Source: "private-host",
		TopIPs: []SSHFailureIP{{IP: "192.0.2.1", Count: total}},
	}
	finding := sshFinding
	finding.Evidence = "raw log private-host 192.0.2.1"
	unknown := domain.Finding{
		Severity: domain.SeverityCritical, Title: "private-host",
		Description: "raw log", Evidence: "192.0.2.1",
	}
	r := report(65, portFinding, finding, portFinding, unknown, finding)
	r.Summary = []byte(`{"checks":8,"completedChecks":6,"checkErrors":["private-host"]}`)
	card := newCardData(r, stats, true)
	expected := []cardFinding{
		{level: "严重", title: "其他安全发现"},
		{level: "高危", title: "SSH 允许密码登录"},
		{level: "提示", title: "有服务对外开放端口"},
	}
	if card.score != 65 || card.sshFailures != "数百次" || !card.partial || len(card.findings) != len(expected) {
		t.Fatalf("unexpected card data: %+v", card)
	}
	for i, want := range expected {
		if card.findings[i] != want {
			t.Errorf("finding %d = %+v, want %+v", i, card.findings[i], want)
		}
	}
	if c := newCardData(r, stats, false); c.sshFailures != "384 次" {
		t.Errorf("exact count = %q", c.sshFailures)
	}
	for _, unavailable := range []SSHFailures{{Total: &total}, {Available: true}} {
		if c := newCardData(r, unavailable, false); c.sshFailures != "" {
			t.Errorf("unavailable statistics were displayed: %q", c.sshFailures)
		}
	}
}

func TestCardCountBuckets(t *testing.T) {
	for count, want := range map[int]string{0: "零次", 1: "少于十次", 9: "少于十次", 10: "数十次", 99: "数十次", 100: "数百次", 999: "数百次", 1000: "千次及以上"} {
		if got := cardCount(count, true); got != want {
			t.Errorf("cardCount(%d) = %q, want %q", count, got, want)
		}
	}
}

func TestCardFontContainsDisplayGlyphs(t *testing.T) {
	typeface, err := opentype.Parse(cardFont)
	if err != nil {
		t.Fatal(err)
	}
	face, err := opentype.NewFace(typeface, &opentype.FaceOptions{Size: 26, DPI: 72})
	if err != nil {
		t.Fatal(err)
	}
	defer face.Close()
	labels := []string{
		"服务器安全体检", "安全分", "等级", "24 小时 SSH 登录失败", "优先处理", "部分检查未完成",
		"已完成的检查未发现异常", "妙计巡御 · github.com/witkitlab/witshield", "其他安全发现", "0123456789 / 100,",
	}
	for _, entry := range catalog {
		labels = append(labels, entry.Title)
	}
	for _, level := range severityLabel {
		labels = append(labels, level)
	}
	for _, score := range []int{100, 80, 60, 0} {
		labels = append(labels, Grade(score))
	}
	for _, count := range []int{0, 1, 10, 100, 1000} {
		labels = append(labels, cardCount(count, true), cardCount(count, false))
	}
	for _, label := range labels {
		for _, r := range label {
			if _, ok := face.GlyphAdvance(r); !ok {
				t.Errorf("embedded font lacks %q for %q", r, label)
			}
		}
	}
}

func TestCardSnapshot(t *testing.T) {
	total := 384
	r := report(65, sshFinding, portFinding)
	path := filepath.Join(t.TempDir(), "share.png")
	if err := writeCard(path, newCardData(r, SSHFailures{Available: true, Total: &total}, true)); err != nil {
		t.Fatal(err)
	}
	pngFile, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer pngFile.Close()
	img, err := png.Decode(pngFile)
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds() != image.Rect(0, 0, 960, 600) {
		t.Errorf("unexpected card dimensions: %v", img.Bounds())
	}
	for _, check := range []struct {
		name  string
		point image.Point
		pixel color.RGBA
	}{
		{"header", image.Pt(12, 12), color.RGBA{20, 41, 50, 255}},
		{"accent", image.Pt(50, 51), color.RGBA{117, 225, 189, 255}},
		{"paper", image.Pt(12, 495), color.RGBA{240, 245, 246, 255}},
		{"top finding", image.Pt(906, 313), color.RGBA{255, 255, 255, 255}},
		{"footer rule", image.Pt(500, 530), color.RGBA{204, 218, 219, 255}},
	} {
		if got := color.RGBAModel.Convert(img.At(check.point.X, check.point.Y)); got != check.pixel {
			t.Errorf("%s at %v = %v, want %v", check.name, check.point, got, check.pixel)
		}
	}
	white := color.RGBA{255, 255, 255, 255}
	if count := countCardPixels(img, image.Rect(590, 137, 814, 182), white); count < 40 {
		t.Errorf("SSH totals appear missing from the snapshot, bright pixels = %d", count)
	}
	without, err := renderCard(newCardData(r, SSHFailures{}, false))
	if err != nil {
		t.Fatal(err)
	}
	if count := countCardPixels(without, image.Rect(590, 137, 814, 182), white); count != 0 {
		t.Errorf("unavailable SSH totals appeared in the snapshot, bright pixels = %d", count)
	}
}

func countCardPixels(img image.Image, rect image.Rectangle, want color.RGBA) int {
	matches := 0
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		for x := rect.Min.X; x < rect.Max.X; x++ {
			if color.RGBAModel.Convert(img.At(x, y)) == want {
				matches++
			}
		}
	}
	return matches
}

func TestRunCardPathAndJSONOutput(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	deps := runDependencies{
		isRoot: func() bool { return false },
		readOS: func() ([]byte, error) { return []byte("ID=debian"), nil },
		runner: &systemRunner{},
		scan: func(context.Context) (domain.Report, func(context.Context) ([]string, error), error) {
			return report(42, sshFinding), nil, nil
		},
	}
	var stdout, stderr bytes.Buffer
	code := runWithDependencies(context.Background(), []string{"--card"}, strings.NewReader(""), &stdout, &stderr, deps)
	if code != 1 || !strings.Contains(stdout.String(), defaultCardPath) {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, &stdout, &stderr)
	}
	if _, err := os.Stat(defaultCardPath); err != nil {
		t.Fatal(err)
	}

	stdout.Reset()
	stderr.Reset()
	path := filepath.Join(dir, "custom.png")
	code = runWithDependencies(context.Background(), []string{"--json", "--card", "--card-out", path, "--card-hide-numbers"}, strings.NewReader(""), &stdout, &stderr, deps)
	if code != 1 || !json.Valid(stdout.Bytes()) || !strings.Contains(stderr.String(), path) {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, &stdout, &stderr)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}

	stdout.Reset()
	stderr.Reset()
	const existing = "existing content"
	if err := os.WriteFile(path, []byte(existing), 0600); err != nil {
		t.Fatal(err)
	}
	code = runWithDependencies(context.Background(), []string{"--card-out", path}, strings.NewReader(""), &stdout, &stderr, deps)
	got, err := os.ReadFile(path)
	if err != nil || code != 2 || !strings.Contains(stderr.String(), "目标已存在") || string(got) != existing {
		t.Fatalf("code=%d stderr=%s contents=%q err=%v", code, &stderr, got, err)
	}

	stdout.Reset()
	stderr.Reset()
	code = runWithDependencies(context.Background(), []string{"--card-out", filepath.Join(dir, "missing", "card.png")}, strings.NewReader(""), &stdout, &stderr, deps)
	if code != 2 || !strings.Contains(stderr.String(), "无法保存分享卡片") {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, &stdout, &stderr)
	}
}

func TestRunCardLicenseWithoutScanning(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := runWithDependencies(context.Background(), []string{"--card-license"}, strings.NewReader(""), &stdout, &stderr, runDependencies{})
	if code != 0 || !strings.Contains(stdout.String(), "SIL OPEN FONT LICENSE Version 1.1") ||
		!strings.Contains(stdout.String(), "Copyright 2014-2021 Adobe") || stderr.Len() != 0 {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, &stdout, &stderr)
	}
}
