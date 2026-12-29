package notify

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSplitMessage(t *testing.T) {
	s := strings.Repeat("line 一二三\n", 1000)
	parts := SplitMessage(s, 500)
	if strings.Join(parts, "") != s {
		t.Fatal("content lost")
	}
	for _, p := range parts {
		if len(p) > 500 {
			t.Fatalf("part too long: %d", len(p))
		}
	}
}

func TestSendTelegram(t *testing.T) {
	var got []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/botTOKEN/sendMessage") {
			w.WriteHeader(404)
			return
		}
		b, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		got = append(got, m)
		w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	err := SendTelegram(TelegramConfig{BotToken: "TOKEN", ChatIDs: []string{"1", "2"}, APIBase: srv.URL}, "<b>hi</b>")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0]["parse_mode"] != "HTML" {
		t.Fatalf("%+v", got)
	}
}

func TestSendTelegramPhotos(t *testing.T) {
	type call struct {
		method, chat, caption, media string
		files                        []string
	}
	var got []call
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			w.WriteHeader(400)
			return
		}
		c := call{method: r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:], chat: r.FormValue("chat_id"), caption: r.FormValue("caption"), media: r.FormValue("media")}
		for _, name := range []string{"photo", "p0", "p1"} {
			if f, _, err := r.FormFile(name); err == nil {
				b, _ := io.ReadAll(f)
				c.files = append(c.files, name+"="+string(b))
			}
		}
		got = append(got, c)
		w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	cfg := TelegramConfig{BotToken: "TOKEN", ChatIDs: []string{"-100"}, APIBase: srv.URL}

	if err := SendTelegramPhotos(cfg, [][]byte{[]byte("img1")}, "<b>cap</b>"); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].method != "sendPhoto" || got[0].caption != "<b>cap</b>" || got[0].chat != "-100" || strings.Join(got[0].files, ",") != "photo=img1" {
		t.Fatalf("%+v", got)
	}

	got = nil
	if err := SendTelegramPhotos(cfg, [][]byte{[]byte("img1"), []byte("img2")}, "<b>cap</b>"); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].method != "sendMediaGroup" || strings.Join(got[0].files, ",") != "p0=img1,p1=img2" {
		t.Fatalf("%+v", got)
	}
	var media []map[string]string
	if err := json.Unmarshal([]byte(got[0].media), &media); err != nil || len(media) != 2 || media[0]["caption"] != "<b>cap</b>" || media[1]["media"] != "attach://p1" {
		t.Fatalf("media %s", got[0].media)
	}
}

func TestBuildMIME(t *testing.T) {
	b := string(buildMIME("a@example.com", "巡检", Email{To: []string{"b@example.com"}, Subject: "报表", HTML: "<p>x</p>"}))
	if !strings.Contains(b, "Subject: =?UTF-8?b?") || !strings.Contains(b, "Content-Transfer-Encoding: base64") {
		t.Fatal(b)
	}
}
