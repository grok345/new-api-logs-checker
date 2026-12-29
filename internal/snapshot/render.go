// Package snapshot renders the by-model view as PNG images for Telegram.
// Images never contain channel names or costs. Rates are from the user's
// point of view: each request counted once, by the outcome of its last
// attempt (see metrics.Metrics).
package snapshot

import (
	"bytes"
	"fmt"
	"html"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"sort"
	"strings"
	"time"

	"golang.org/x/image/font"
	"golang.org/x/image/math/fixed"

	"github.com/grok345/new-api-logs-checker/internal/metrics"
	"github.com/grok345/new-api-logs-checker/internal/query"
	"github.com/grok345/new-api-logs-checker/internal/settings"
	"github.com/grok345/new-api-logs-checker/internal/timeutil"
)

// Options control a snapshot.
type Options struct {
	Name       string // shown in the title, e.g. "VIP 每小时"
	Highlight  settings.Highlight
	SmallTok   int64
	MaxModels  int  // per group, most requested first
	HideGroups bool // "分组 1", "分组 2" … instead of the real names
	Now        time.Time
}

// Result is the rendered snapshot: one or more pages (PNG) and a caption
// (Telegram HTML) summarising each group.
type Result struct {
	Pages   [][]byte
	Caption string
}

// Layout in logical pixels; images are drawn at 2x for phone screens.
// Telegram shrinks photos whose long side exceeds 2560 px, so long lists are
// split into pages.
const (
	scale    = 2.0
	width    = 540.0
	pad      = 18.0
	maxPageH = 1270.0
	headerH  = 70.0
	footerH  = 72.0
	bandH    = 64.0
	rowH     = 56.0
	moreH    = 28.0
)

var (
	cText   = color.RGBA{0x22, 0x22, 0x22, 0xff}
	cMuted  = color.RGBA{0x77, 0x77, 0x77, 0xff}
	cFaint  = color.RGBA{0xa0, 0xa0, 0xa0, 0xff}
	cLine   = color.RGBA{0xec, 0xec, 0xec, 0xff}
	cBand   = color.RGBA{0xee, 0xf4, 0xfd, 0xff}
	cAccent = color.RGBA{0x20, 0x80, 0xf0, 0xff}
	cGood   = color.RGBA{0x18, 0xa0, 0x58, 0xff}
	cBad    = color.RGBA{0xd0, 0x30, 0x50, 0xff}
	cWarn   = color.RGBA{0xf0, 0xa0, 0x20, 0xff}
	cZero   = color.RGBA{0x55, 0x55, 0x55, 0xff}
	cSmall  = color.RGBA{0xbb, 0xbb, 0xbb, 0xff}
	cTrack  = color.RGBA{0xee, 0xee, 0xee, 0xff}
)

type blockKind int

const (
	kBand blockKind = iota
	kRow
	kMore
)

type block struct {
	kind  blockKind
	group string // display name
	node  *query.Node
	cont  bool   // band repeated at the top of a new page
	text  string // kMore
}

func (b block) height() float64 {
	switch b.kind {
	case kBand:
		return bandH
	case kRow:
		return rowH
	}
	return moreH
}

// Render draws tree (built in model mode) as one or more PNG pages.
func Render(tree *query.TreeResult, o Options) (*Result, error) {
	if err := loadFonts(); err != nil {
		return nil, err
	}
	o = o.withDefaults()
	title := o.title()
	var blocks []block
	var caption strings.Builder
	fmt.Fprintf(&caption, "<b>%s</b> · %s", html.EscapeString(title), html.EscapeString(tree.Range.Label))
	for _, g := range selectGroups(tree, o) {
		blocks = append(blocks, block{kind: kBand, group: g.Name, node: g.Node})
		fmt.Fprintf(&caption, "\n%s：成功率 <b>%s</b> · 请求 %s", html.EscapeString(g.Name), pct(g.Node.M.USuccRate), humanInt(g.Node.M.UReq))
		for _, n := range g.Models {
			blocks = append(blocks, block{kind: kRow, group: g.Name, node: n})
		}
		if g.RestN > 0 {
			blocks = append(blocks, block{kind: kMore, group: g.Name, text: fmt.Sprintf("另有 %d 个模型未列出（共 %s 次请求）", g.RestN, humanInt(g.RestReq))})
		}
	}

	// paginate
	var pages [][]block
	var cur []block
	h := 0.0
	avail := maxPageH - headerH - footerH
	for _, b := range blocks {
		if len(cur) > 0 && h+b.height() > avail {
			pages = append(pages, cur)
			cur, h = nil, 0
			if b.kind != kBand { // repeat the group header on the new page
				var band block
				for i := len(blocks) - 1; i >= 0; i-- {
					if blocks[i].kind == kBand && blocks[i].group == b.group {
						band = blocks[i]
						break
					}
				}
				band.cont = true
				cur = append(cur, band)
				h += band.height()
			}
		}
		cur = append(cur, b)
		h += b.height()
	}
	if len(cur) > 0 || len(pages) == 0 {
		pages = append(pages, cur)
	}

	res := &Result{Caption: caption.String()}
	for i, p := range pages {
		png, err := drawPage(tree, o, title, p, i+1, len(pages))
		if err != nil {
			return nil, err
		}
		res.Pages = append(res.Pages, png)
	}
	return res, nil
}

func (o Options) withDefaults() Options {
	if o.MaxModels <= 0 {
		o.MaxModels = 30
	}
	if o.Now.IsZero() {
		o.Now = time.Now()
	}
	return o
}

func (o Options) title() string {
	if o.Name != "" {
		return o.Name
	}
	return "模型巡检"
}

// groupSel is one group of a snapshot with the models it lists.
type groupSel struct {
	Name    string // display name ("分组 vip" or an alias)
	Node    *query.Node
	Models  []*query.Node // most requested first, at most MaxModels
	RestN   int           // models not listed
	RestReq int64         // their requests
}

// selectGroups picks the groups with data (tree order) and their models.
func selectGroups(tree *query.TreeResult, o Options) []groupSel {
	var groups []*query.Node
	for _, g := range tree.Groups {
		if g.M.Req > 0 || len(g.Children) > 0 {
			groups = append(groups, g)
		}
	}
	alias := map[*query.Node]string{}
	if o.HideGroups { // aliases follow name order
		sorted := append([]*query.Node(nil), groups...)
		sort.Slice(sorted, func(i, j int) bool { return sorted[i].Group < sorted[j].Group })
		for i, g := range sorted {
			alias[g] = fmt.Sprintf("分组 %d", i+1)
		}
	}
	out := make([]groupSel, 0, len(groups))
	for _, g := range groups {
		gs := groupSel{Name: "分组 " + g.Name, Node: g}
		if a, ok := alias[g]; ok {
			gs.Name = a
		}
		models := make([]*query.Node, 0, len(g.Children))
		for _, n := range g.Children {
			if n.Level == query.LevelModel && n.M.UReq > 0 {
				models = append(models, n)
			}
		}
		sort.SliceStable(models, func(i, j int) bool { return models[i].M.UReq > models[j].M.UReq })
		gs.Models = models
		if len(models) > o.MaxModels {
			gs.Models = models[:o.MaxModels]
			for _, n := range models[o.MaxModels:] {
				gs.RestN++
				gs.RestReq += n.M.UReq
			}
		}
		out = append(out, gs)
	}
	return out
}

// ---------- drawing ----------

type canvas struct {
	img *image.RGBA
	f   *faces
}

func (c *canvas) rect(x, y, w, h float64, col color.Color) {
	r := image.Rect(int(math.Round(x*scale)), int(math.Round(y*scale)), int(math.Round((x+w)*scale)), int(math.Round((y+h)*scale)))
	draw.Draw(c.img, r, image.NewUniform(col), image.Point{}, draw.Src)
}

func (c *canvas) measure(s string, size float64, isBold bool) float64 {
	return float64(font.MeasureString(c.f.get(isBold, size), s)) / 64 / scale
}

// text draws s with its baseline at y and returns the advance (logical px).
func (c *canvas) text(x, y float64, s string, size float64, isBold bool, col color.Color) float64 {
	d := font.Drawer{
		Dst: c.img, Src: image.NewUniform(col), Face: c.f.get(isBold, size),
		Dot: fixed.Point26_6{X: fixed.Int26_6(x * scale * 64), Y: fixed.Int26_6(y * scale * 64)},
	}
	d.DrawString(s)
	return float64(d.Dot.X)/64/scale - x
}

// fit truncates s with "…" to at most w logical px.
func (c *canvas) fit(s string, size float64, isBold bool, w float64) string {
	if c.measure(s, size, isBold) <= w {
		return s
	}
	r := []rune(s)
	for len(r) > 1 {
		r = r[:len(r)-1]
		if t := string(r) + "…"; c.measure(t, size, isBold) <= w {
			return t
		}
	}
	return "…"
}

type run struct {
	s    string
	col  color.Color
	bold bool
}

// runs draws segments separated by " · ", dropping trailing segments that do
// not fit in w.
func (c *canvas) runs(x, y, w, size float64, segs [][]run) {
	sep := " · "
	sepW := c.measure(sep, size, false)
	total := 0.0
	n := 0
	for i, seg := range segs {
		sw := 0.0
		for _, r := range seg {
			sw += c.measure(r.s, size, r.bold)
		}
		if i > 0 {
			sw += sepW
		}
		if total+sw > w {
			break
		}
		total += sw
		n++
	}
	for i, seg := range segs[:n] {
		if i > 0 {
			x += c.text(x, y, sep, size, false, cFaint)
		}
		for _, r := range seg {
			x += c.text(x, y, r.s, size, r.bold, r.col)
		}
	}
}

// bar draws the user-view outcome breakdown of m.
func (c *canvas) bar(x, y, w, h float64, m metrics.Metrics) {
	c.rect(x, y, w, h, cTrack)
	if m.UBase <= 0 {
		return
	}
	parts := []struct {
		n   int64
		col color.Color
	}{{m.Succ, cGood}, {m.UErr, cBad}, {m.StreamErr, cWarn}, {m.BadZero, cZero}, {m.BadSmall, cSmall}}
	pos := x
	for _, p := range parts {
		if p.n <= 0 {
			continue
		}
		pw := w * float64(p.n) / float64(m.UBase)
		if pos+pw > x+w {
			pw = x + w - pos
		}
		c.rect(pos, y, pw, h, p.col)
		pos += pw
	}
}

func drawPage(tree *query.TreeResult, o Options, title string, blocks []block, page, pages int) ([]byte, error) {
	h := headerH + footerH
	for _, b := range blocks {
		h += b.height()
	}
	if len(blocks) == 0 {
		h += moreH
	}
	c := &canvas{
		img: image.NewRGBA(image.Rect(0, 0, int(width*scale), int(math.Ceil(h*scale)))),
		f:   &faces{scale: scale, m: map[faceKey]font.Face{}},
	}
	c.rect(0, 0, width, h, color.White)
	hl := o.Highlight

	// header
	c.text(pad, 32, c.fit(title+" · "+tree.Range.Label, 19, true, width-2*pad), 19, true, cText)
	sub := fmt.Sprintf("%s – %s · 生成于 %s", fmtTs(tree.Range.From), fmtTs(tree.Range.To), o.Now.In(timeutil.Loc).Format("01-02 15:04"))
	if pages > 1 {
		sub += fmt.Sprintf(" · 第 %d/%d 页", page, pages)
	}
	c.text(pad, 54, sub, 12, false, cMuted)
	y := headerH

	if len(blocks) == 0 {
		c.text(pad, y+18, "该时间段内没有数据", 13, false, cMuted)
		y += moreH
	}
	for _, b := range blocks {
		switch b.kind {
		case kBand:
			m := b.node.M
			c.rect(0, y+2, width, bandH-6, cBand)
			c.rect(0, y+2, 4, bandH-6, cAccent)
			name := b.group
			if b.cont {
				name += "（续）"
			}
			right := c.rateRight(width-pad, y+25, m, b.node.P, 18, "成功率 ", hl)
			c.text(pad, y+25, c.fit(name, 16, true, right-pad-10), 16, true, cText)
			c.runs(pad, y+44, width-2*pad, 12, detailSegs(m, hl, false, b.node))
			c.bar(pad, y+50, width-2*pad, 4, m)
		case kRow:
			n := b.node
			right := c.rateRight(width-pad, y+23, n.M, n.P, 17, "", hl)
			c.text(pad, y+23, c.fit(n.Name, 15, true, right-pad-10), 15, true, cText)
			c.runs(pad, y+41, width-2*pad, 12, detailSegs(n.M, hl, true, n))
			c.bar(pad, y+47, width-2*pad, 3, n.M)
			c.rect(pad, y+rowH-1, width-2*pad, 1, cLine)
		case kMore:
			c.text(pad, y+19, b.text, 12, false, cMuted)
		}
		y += b.height()
	}

	// footer: legend
	y += 18
	note := "用户视角：每个请求按重试后的最终结果计一次，用户错误和用户取消不计入"
	c.text(pad, y, c.fit(note, 11, false, width-2*pad), 11, false, cMuted)
	y += 16
	note = fmt.Sprintf("成功 = 未报错、未中断且输出 ≥ %d token", o.SmallTok)
	if hl.SuccRate > 0 {
		note += " · 成功率 ≥ " + strings.TrimSuffix(fmt.Sprintf("%.1f", hl.SuccRate*100), ".0") + "% 为绿，红色 = 超过阈值"
	}
	if tree.Prev != nil {
		note += " · ↑↓ 较上期（百分点）"
	}
	c.text(pad, y, c.fit(note, 11, false, width-2*pad), 11, false, cMuted)
	y += 20
	x := pad
	for _, l := range []struct {
		s   string
		col color.Color
	}{{"成功", cGood}, {"报错", cBad}, {"流中断", cWarn}, {"0 token", cZero}, {fmt.Sprintf("小 token（< %d）", o.SmallTok), cSmall}} {
		c.rect(x, y-8, 9, 9, l.col)
		x += 13
		x += c.text(x, y, l.s, 11, false, cMuted) + 12
	}
	brand := "new-api-logs-checker"
	c.text(width-pad-c.measure(brand, 11, false), y, brand, 11, false, cFaint)

	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	if err := enc.Encode(&buf, c.img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// rateRight draws the success rate right-aligned at xr (with its change
// against the previous period) and returns the left edge of what was drawn.
func (c *canvas) rateRight(xr, y float64, m metrics.Metrics, p *metrics.Metrics, size float64, label string, hl settings.Highlight) float64 {
	s := pct(m.USuccRate)
	col := cText // success rates are green at/above the target, never red
	if m.USuccRate >= 0 && hl.SuccRate > 0 && m.USuccRate >= hl.SuccRate {
		col = cGood
	}
	x := xr - c.measure(s, size, true)
	c.text(x, y, s, size, true, col)
	if p != nil && p.USuccRate >= 0 && m.USuccRate >= 0 {
		if d := (m.USuccRate - p.USuccRate) * 100; math.Abs(d) >= 0.1 {
			ds, dc := fmt.Sprintf("↑%.1f", d), cGood
			if d < 0 {
				ds, dc = fmt.Sprintf("↓%.1f", -d), cBad
			}
			x -= c.measure(ds, 11, false) + 6
			c.text(x, y, ds, 11, false, dc)
		}
	}
	if label != "" {
		x -= c.measure(label, 12, false) + 2
		c.text(x, y, label, 12, false, cMuted)
	}
	return x
}

func detailSegs(m metrics.Metrics, hl settings.Highlight, model bool, n *query.Node) [][]run {
	rate := func(v, th float64) run {
		col := color.Color(cMuted)
		if th > 0 && v > th {
			col = cBad
		}
		return run{pct(v), col, false}
	}
	segs := [][]run{{{"请求 ", cMuted, false}, {humanInt(m.UReq), cText, false}}}
	segs = append(segs, []run{{"报错 ", cMuted, false}, rate(m.UErrRate, hl.ErrRate)})
	if n.TokExcluded {
		segs = append(segs, []run{{"不统计 token", cMuted, false}})
	} else if m.TokN > 0 {
		segs = append(segs, []run{{"0/小 ", cMuted, false}, rate(m.ZeroRate, hl.ZeroRate), {"/", cFaint, false}, rate(m.SmallRate, hl.SmallRate)})
	}
	if m.Stream > 0 {
		segs = append(segs, []run{{"中断 ", cMuted, false}, rate(m.StreamErrRate, hl.StreamErrRate)})
	}
	if m.FlowStream >= 0 {
		col := color.Color(cMuted)
		if model && n.SpeedFlag != "" {
			col = cBad
		}
		segs = append(segs, []run{{tps(m.FlowStream) + " t/s", col, false}})
	}
	if m.Frt.Cnt > 0 {
		segs = append(segs, []run{{"首字 ", cMuted, false}, {fmt.Sprintf("%.1fs", m.Frt.P90/1000), cMuted, false}})
	}
	return segs
}

func pct(v float64) string {
	if v < 0 {
		return "—"
	}
	return fmt.Sprintf("%.1f%%", v*100)
}

func tps(v float64) string {
	if v >= 100 {
		return fmt.Sprintf("%.0f", v)
	}
	return fmt.Sprintf("%.1f", v)
}

func fmtTs(ts int64) string { return time.Unix(ts, 0).In(timeutil.Loc).Format("01-02 15:04") }

func humanInt(v int64) string {
	s := fmt.Sprint(v)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}
