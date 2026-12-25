package phoneapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	authapi "github.com/SORNISITH/auth-api"
	"github.com/SORNISITH/auth-api/database/sqlstore"
	dbconnector "github.com/SORNISITH/db-connector"
	telegramapi "github.com/SORNISITH/telegram-api"
	"github.com/gin-gonic/gin"
)

// fakeTelegram is a small copy of the Bot API.
type fakeTelegram struct {
	mu    sync.Mutex
	inbox []string
	sent  []string
	id    int
}

func (b *fakeTelegram) write(chat int, more string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.id++
	b.inbox = append(b.inbox, fmt.Sprintf(`{"update_id":%d,"message":{"from":{"id":%d},"chat":{"id":%d,"type":"private"},%s}}`, b.id, chat, chat, more))
}

func (b *fakeTelegram) ServeHTTP(w http.ResponseWriter, q *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch strings.TrimPrefix(q.URL.Path, "/botSECRET/") {
	case "getMe":
		fmt.Fprint(w, `{"ok":true,"result":{"username":"sok_bot"}}`)
	case "getUpdates":
		fmt.Fprintf(w, `{"ok":true,"result":[%s]}`, strings.Join(b.inbox, ","))
		b.inbox = nil
		time.Sleep(5 * time.Millisecond)
	case "sendMessage":
		var in struct {
			Chat int `json:"chat_id"`
			Text string
		}
		_ = json.NewDecoder(q.Body).Decode(&in)
		b.sent = append(b.sent, fmt.Sprint(in.Chat, " ", in.Text))
		fmt.Fprint(w, `{"ok":true,"result":{}}`)
	}
}

func (b *fakeTelegram) wait(t *testing.T, pattern string) string {
	t.Helper()
	for range 200 {
		b.mu.Lock()
		found := regexp.MustCompile(pattern).FindStringSubmatch(strings.Join(b.sent, "\n"))
		if found != nil {
			b.sent = nil
		}
		b.mu.Unlock()
		if found != nil {
			return found[len(found)-1]
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s did not come: %q", pattern, b.sent)
	return ""
}

func TestLogin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := dbconnector.Open(t.Context(), dbconnector.Config{Dialect: dbconnector.SQLite, DSN: filepath.Join(t.TempDir(), "a.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	fake := &fakeTelegram{}
	api := httptest.NewServer(fake)
	defer api.Close()
	bot := telegramapi.New(telegramapi.Config{Token: "SECRET", API: api.URL, DB: db.DB})
	if err := bot.Init(); err != nil {
		t.Fatal(err)
	}
	defer bot.Close()
	var sent []string
	r := gin.New()
	server := httptest.NewServer(r)
	defer server.Close()
	m := New(Config{Router: r, DB: db.DB, Name: "Sok Shop", Bot: bot, Senders: []Sender{{Name: "sms", Label: "SMS", Send: func(_ context.Context, phone, code string) error {
		sent = append(sent, phone, code)
		return nil
	}}}})
	if err := m.Init(); err != nil {
		t.Fatal(err)
	}
	auth := authapi.New(authapi.Config{Router: r, Database: sqlstore.New(sqlstore.Config{DB: db.DB, Dialect: "sqlite"}), SessionKey: []byte(strings.Repeat("k", 32)), PublicBaseURL: server.URL, Providers: []authapi.Provider{m}})
	if err := auth.Init(); err != nil {
		t.Fatal(err)
	}
	r.GET("/me", auth.RequireAuth(), func(c *gin.Context) {
		user, _ := auth.CurrentUser(c)
		c.String(200, user.ID+" "+user.Username)
	})

	browser := func() *http.Client {
		jar, _ := cookiejar.New(nil)
		return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	get := func(c *http.Client, path string) (int, string) {
		t.Helper()
		q, err := c.Get(path)
		if err != nil {
			t.Fatal(err)
		}
		defer q.Body.Close()
		var b strings.Builder
		_, _ = fmt.Fprint(&b, q.Header.Get("Location"))
		buffer := make([]byte, 64<<10)
		for {
			n, err := q.Body.Read(buffer)
			b.Write(buffer[:n])
			if err != nil {
				break
			}
		}
		return q.StatusCode, b.String()
	}
	open := func(c *http.Client) string {
		t.Helper()
		_, page := get(c, server.URL+"/api/oauth/phone")
		found := regexp.MustCompile(`data-callback="([^"]+)"`).FindStringSubmatch(page)
		if found == nil {
			t.Fatal(page)
		}
		return strings.ReplaceAll(strings.ReplaceAll(found[1], "&amp;", "&"), "&#43;", "+")
	}
	post := func(path string, in map[string]string, want int) map[string]string {
		t.Helper()
		data, _ := json.Marshal(in)
		q, err := http.Post(server.URL+"/api/phone"+path, "application/json", strings.NewReader(string(data)))
		if err != nil {
			t.Fatal(err)
		}
		defer q.Body.Close()
		out := map[string]string{}
		_ = json.NewDecoder(q.Body).Decode(&out)
		if q.StatusCode != want {
			t.Fatal(path, in, q.StatusCode, out)
		}
		return out
	}
	finish := func(c *http.Client, callback, token string) (int, string) {
		t.Helper()
		status, _ := get(c, callback+"&token="+url.QueryEscape(token))
		_, me := get(c, server.URL+"/me")
		return status, me
	}

	// Free, with the bot.
	ann := browser()
	callback := open(ann)
	start := post("/start", map[string]string{"way": "telegram"}, 200)
	if start["link"] != "https://t.me/sok_bot?start=login_"+start["id"] {
		t.Fatal(start)
	}
	post("/check", map[string]string{"id": start["id"], "code": "000000"}, 410) // no code yet
	fake.write(7, `"text":"/start login_`+start["id"]+`"`)
	fake.wait(t, `7 Sok Shop: press`)
	fake.write(7, `"contact":{"phone_number":"85599999999","user_id":8}`) // the number of another person
	fake.write(7, `"contact":{"phone_number":"85512345678","user_id":7}`)
	code := fake.wait(t, `7 Sok Shop: (\d{6})`)
	token := post("/check", map[string]string{"id": start["id"], "code": code}, 200)["token"]
	post("/check", map[string]string{"id": start["id"], "code": code}, 410)
	if status, me := finish(browser(), callback, token); status == http.StatusFound && !strings.Contains(me, "false") {
		t.Fatal("the login works in another browser: ", me)
	}
	status, me := finish(ann, callback, token)
	if !strings.Contains(me, "user-") || strings.Contains(me, "12345678") {
		t.Fatal(status, me)
	}
	if status, _ := finish(browser(), open(browser()), token); status == http.StatusFound {
		t.Error("the token works twice")
	}

	// A paid way with the same number is the same account.
	phone := browser()
	callback = open(phone)
	start = post("/start", map[string]string{"way": "sms", "phone": "012 345 678"}, 200)
	if len(sent) != 2 || sent[0] != "+85512345678" {
		t.Fatal(sent)
	}
	post("/check", map[string]string{"id": start["id"], "code": "x"}, 400)
	if _, again := finish(phone, callback, post("/check", map[string]string{"id": start["id"], "code": sent[1]}, 200)["token"]); again != me {
		t.Error("another account: ", again, me)
	}
	// Five wrong tries end the code.
	start = post("/start", map[string]string{"way": "sms", "phone": "+855 (0)12 345 678"}, 200)
	for range maxTries {
		post("/check", map[string]string{"id": start["id"], "code": "x"}, 400)
	}
	post("/check", map[string]string{"id": start["id"], "code": sent[3]}, 410)
	post("/start", map[string]string{"way": "sms", "phone": "+1 900 555 0100"}, 400) // expensive country
	post("/start", map[string]string{"way": "sms", "phone": "85512345678"}, 200)
	post("/start", map[string]string{"way": "sms", "phone": "12345678"}, 200)
	post("/start", map[string]string{"way": "sms", "phone": "012345678"}, 429)
	if q, _ := http.Post(server.URL+"/api/phone/start", "text/plain", strings.NewReader(`{"way":"telegram"}`)); q.StatusCode != 400 {
		t.Error("a form of another website works: ", q.StatusCode)
	}
}

func TestSenders(t *testing.T) {
	var got string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		var in map[string]any
		_ = json.NewDecoder(q.Body).Decode(&in)
		data, _ := json.Marshal(in)
		got = q.URL.Path + " " + q.Header.Get("Authorization") + " " + string(data)
		if in["code"] == "refuse" {
			fmt.Fprint(w, `{"ok":false,"error":"PHONE_NUMBER_INVALID"}`)
			return
		}
		fmt.Fprint(w, `{"ok":true}`)
	}))
	defer server.Close()
	if err := gateway("T", server.URL).Send(t.Context(), "+85512345678", "123456"); err != nil || got != `/sendVerificationMessage Bearer T {"code":"123456","phone_number":"+85512345678","ttl":600}` {
		t.Error(got, err)
	}
	if err := gateway("T", server.URL).Send(t.Context(), "+1", "refuse"); err == nil || !strings.Contains(err.Error(), "PHONE_NUMBER_INVALID") {
		t.Error(err)
	}
	if err := WhatsApp(WhatsAppConfig{Token: "T", PhoneID: "9", Template: "login_code", API: server.URL}).Send(t.Context(), "+85512345678", "123456"); err != nil || !strings.Contains(got, "/9/messages") || strings.Count(got, `"text":"123456"`) != 2 || !strings.Contains(got, `"to":"85512345678"`) {
		t.Error(got, err)
	}
	var refused *Error
	if _, err := New(Config{}).Number("12"); !errors.As(err, &refused) {
		t.Error(err)
	}
}
