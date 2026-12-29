package snapshot

import (
	"bytes"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/grok345/new-api-logs-checker/internal/metrics"
	"github.com/grok345/new-api-logs-checker/internal/query"
	"github.com/grok345/new-api-logs-checker/internal/settings"
)

func node(level, name string, a metrics.Agg) *query.Node {
	m := metrics.Compute(&a, metrics.Thresholds{SmallTok: 800, QuotaPerUnit: 500000})
	return &query.Node{Level: level, Name: name, Group: name, M: m}
}

func agg(ok, err, small, zero, serr int64) metrics.Agg {
	a := metrics.Agg{Ok: ok, Err: err, Stream: ok, StreamErr: serr, FlowSSum: 55000 * ok, FlowSCnt: ok}
	a.Tok[0] = zero
	a.Tok[3] = small
	a.Tok[12] = ok - zero - small
	a.StopTok[3] = serr
	a.UErr[metrics.UErrBucket(503)] = err
	a.Frt[2], a.FrtCnt = ok, ok
	return a
}

func testTree(models int) *query.TreeResult {
	g := node(query.LevelGroup, "vip", agg(1000, 20, 100, 5, 10))
	for i := 0; i < models; i++ {
		n := node(query.LevelModel, fmt.Sprintf("gemini-3.%d-flash-preview-very-long-name-%d", i, i), agg(int64(500-i), int64(i%7), int64(10+i*3), int64(i%3), int64(i%4)))
		g.Children = append(g.Children, n)
	}
	g.Children[0].Name = "model-4-pro"
	g.Children[0].SpeedFlag = "slow"
	p := g.M
	p.USuccRate += 0.05
	g.P = &p
	return &query.TreeResult{
		Mode: query.ModeModel, Range: query.TimeRange{Label: "最近 1 小时", From: 1764482400, To: 1764486000},
		Groups: []*query.Node{g}, Prev: &query.TimeRange{},
	}
}

func opts() Options {
	return Options{
		Name: "VIP 每小时", SmallTok: 800, MaxModels: 30, Now: time.Unix(1764486000, 0),
		Highlight: settings.Default().Metrics.Highlight,
	}
}

func TestRenderPages(t *testing.T) {
	res, err := Render(testTree(8), opts())
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Pages) != 1 {
		t.Fatalf("pages %d", len(res.Pages))
	}
	img, err := png.Decode(bytes.NewReader(res.Pages[0]))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != int(width*scale) || b.Dy() > int(maxPageH*scale)+2 {
		t.Fatalf("size %v", b)
	}
	if !strings.Contains(res.Caption, "VIP 每小时") || !strings.Contains(res.Caption, "分组 vip：成功率 <b>") {
		t.Fatal(res.Caption)
	}

	// many models: split into pages no taller than Telegram's limit, capped by MaxModels
	o := opts()
	o.MaxModels = 40
	res, err = Render(testTree(60), o)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Pages) < 2 {
		t.Fatalf("pages %d", len(res.Pages))
	}
	for i, p := range res.Pages {
		img, err := png.Decode(bytes.NewReader(p))
		if err != nil {
			t.Fatal(err)
		}
		if img.Bounds().Dy() > 2560 {
			t.Fatalf("page %d too tall: %v", i, img.Bounds())
		}
	}
	if dir := os.Getenv("SNAPSHOT_OUT"); dir != "" {
		for i, p := range res.Pages {
			_ = os.WriteFile(filepath.Join(dir, fmt.Sprintf("snapshot-%d.png", i+1)), p, 0o644)
		}
	}

	// hidden group names
	o.HideGroups = true
	res, _ = Render(testTree(2), o)
	if strings.Contains(res.Caption, "vip") || !strings.Contains(res.Caption, "分组 1") {
		t.Fatal(res.Caption)
	}

	// empty tree
	res, err = Render(&query.TreeResult{Range: query.TimeRange{Label: "x"}}, opts())
	if err != nil || len(res.Pages) != 1 {
		t.Fatal(err)
	}
}

func TestRenderText(t *testing.T) {
	tree := testTree(3)
	tree.Groups[0].Children[1].Name = "<b>evil</b>"
	o := opts()
	txt := RenderText(tree, o)
	for _, want := range []string{"📊 <b>VIP 每小时</b> · 最近 1 小时", "<b>分组 vip</b>  成功率 <b>", "<b>model-4-pro</b>", "&lt;b&gt;evil&lt;/b&gt;", "t/s⚠️", "↓5.0"} {
		if !strings.Contains(txt, want) {
			t.Fatalf("missing %q in:\n%s", want, txt)
		}
	}
	if strings.Contains(txt, "<b>evil</b>") {
		t.Fatal("model names must be escaped")
	}
	// lines stay short enough for a phone
	for _, l := range strings.Split(txt, "\n") {
		if strings.HasPrefix(l, "<i>") {
			continue
		}
		if n := len([]rune(l)); n > 60 {
			t.Fatalf("line too long (%d): %s", n, l)
		}
	}
	if dir := os.Getenv("SNAPSHOT_OUT"); dir != "" {
		_ = os.WriteFile(filepath.Join(dir, "snapshot.txt"), []byte(txt), 0o644)
	}
	// limited models and hidden groups
	o.MaxModels, o.HideGroups = 1, true
	txt = RenderText(testTree(3), o)
	if !strings.Contains(txt, "另有 2 个模型未列出") || strings.Contains(txt, "vip") {
		t.Fatal(txt)
	}
}
