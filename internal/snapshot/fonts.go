package snapshot

import (
	"bytes"
	"compress/gzip"
	"embed"
	"fmt"
	"io"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
)

// Noto Sans SC (SIL Open Font License 1.1, see fonts/OFL.txt), subset to
// ASCII, Latin-1, GB2312 and a few symbols by tools/fontsubset/build.sh.
//
//go:embed fonts/NotoSansSC-Regular.ttf.gz fonts/NotoSansSC-Bold.ttf.gz
var fontFS embed.FS

var (
	fontOnce      sync.Once
	regular, bold *opentype.Font
	fontErr       error
)

func loadFonts() error {
	fontOnce.Do(func() {
		load := func(name string) (*opentype.Font, error) {
			gz, err := fontFS.ReadFile("fonts/" + name)
			if err != nil {
				return nil, err
			}
			zr, err := gzip.NewReader(bytes.NewReader(gz))
			if err != nil {
				return nil, err
			}
			raw, err := io.ReadAll(zr)
			if err != nil {
				return nil, err
			}
			return opentype.Parse(raw)
		}
		if regular, fontErr = load("NotoSansSC-Regular.ttf.gz"); fontErr != nil {
			fontErr = fmt.Errorf("加载字体失败: %w", fontErr)
			return
		}
		if bold, fontErr = load("NotoSansSC-Bold.ttf.gz"); fontErr != nil {
			fontErr = fmt.Errorf("加载字体失败: %w", fontErr)
		}
	})
	return fontErr
}

// faces caches font faces of one render (faces are not safe for concurrent use).
type faces struct {
	scale float64
	m     map[faceKey]font.Face
}

type faceKey struct {
	bold bool
	size float64
}

func (f *faces) get(isBold bool, size float64) font.Face {
	k := faceKey{isBold, size}
	if fc, ok := f.m[k]; ok {
		return fc
	}
	src := regular
	if isBold {
		src = bold
	}
	fc, err := opentype.NewFace(src, &opentype.FaceOptions{Size: size * f.scale, DPI: 72, Hinting: font.HintingNone})
	if err != nil { // only fails on invalid options
		panic(err)
	}
	f.m[k] = fc
	return fc
}
