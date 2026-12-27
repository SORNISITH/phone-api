// Package phoneapi:
//
//	phone := phoneapi.New(phoneapi.Config{Router: r, DB: db.DB, Dialect: string(db.Dialect), Name: "Sok Shop", Bot: bot})
//	err := phone.Init()
//	authapi.Config{Providers: []authapi.Provider{phone}}
//
// Routes: POST /api/phone/start  POST /api/phone/check
// Custom: Config{Senders: []phoneapi.Sender{phoneapi.Gateway(token), phoneapi.WhatsApp(config), {Name: "sms", Label: "SMS", Send: mySMS}}}
package phoneapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"math/big"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	authapi "github.com/SORNISITH/auth-api"
	dbtable "github.com/SORNISITH/db-table"
	telegramapi "github.com/SORNISITH/telegram-api"
	"github.com/gin-gonic/gin"
)

// Config [Public]: settings and dependencies.
type Config struct {
	Router    gin.IRouter         // required
	DB        *sql.DB             // required
	Dialect   string              // "sqlite" (default) | "postgres" | "mysql"
	Table     string              // "nz_phone_logins" (default)
	Prefix    string              // "/api/phone" (default)
	Name      string              // "Sok Shop", in the message with the code
	Bot       *telegramapi.Module // free: the person shares the number with your bot
	Senders   []Sender            // paid: phoneapi.Gateway(token), phoneapi.WhatsApp(config) or your own
	Country   string              // "855" (default), for numbers such as 012 345 678
	Countries []string            // []string{"855", "66"}: countries that get paid codes, "*" = all; only Country (default)
	MaxPerDay int                 // 500 (default), paid codes of the whole app in 24 hours
	Text      map[string]string   // {"Send the code": "ផ្ញើលេខកូដ"}, words of the page
	Logger    *slog.Logger        // slog.Default() (default)
}

// Sender [Public]: a way to send a code to a phone.
type Sender struct {
	Name  string // "whatsapp"
	Label string // "WhatsApp", on the page
	Send  func(ctx context.Context, phone, code string) error
}

// login [Private]: one try to sign in.
type login struct {
	ID        string `db:"id,key,size=26"`
	Way       string `db:"way,size=40"`
	Phone     string `db:"phone,size=20,index"`
	Chat      int64  `db:"chat,index"`
	IP        string `db:"ip,size=64,index"`
	Code      string `db:"code,size=64"` // hash
	Tries     int64  `db:"tries"`
	Token     string `db:"token,size=64,index"` // hash
	CreatedAt int64  `db:"created_at,index"`
}

const (
	telegram   = "telegram"
	codeTime   = 10 * time.Minute
	maxTries   = 5
	perPhone   = 4  // codes of one number in an hour
	perAddress = 40 // starts of one IP address in an hour, phones share one
)

// Module [Public]: sign-in with a phone number.
type Module struct {
	config Config
	table  dbtable.Table[login]
}

// Error [Public]: a message for the user with its HTTP status.
type Error struct {
	Status  int
	Message string
}

// Error [Public]: returns the message.
func (e *Error) Error() string { return e.Message }

var _ interface {
	authapi.InteractiveProvider
	authapi.CallbackProvider
} = (*Module)(nil)

//go:embed page.js
var pageScript []byte

//go:embed page.html
var pageHTML string

var page = template.Must(template.New("page").Parse(pageHTML))

// New [Public]: creates the module.
func New(config Config) *Module {
	or := func(value *string, fallback string) {
		if *value == "" {
			*value = fallback
		}
	}
	or(&config.Dialect, "sqlite")
	or(&config.Table, "nz_phone_logins")
	or(&config.Prefix, "/api/phone")
	or(&config.Name, "My app")
	or(&config.Country, "855")
	if len(config.Countries) == 0 {
		config.Countries = []string{config.Country}
	}
	if config.MaxPerDay <= 0 {
		config.MaxPerDay = 500
	}
	if config.Logger == nil {
		config.Logger = slog.Default()
	}
	return &Module{config, dbtable.Table[login]{DB: config.DB, Dialect: config.Dialect, Name: config.Table}}
}

// Init [Public]: creates the table, mounts the routes and listens to the bot.
func (m *Module) Init() error {
	c := m.config
	if c.Router == nil || c.DB == nil {
		return errors.New("phone-api: Router and DB are required")
	}
	if c.Bot == nil && len(c.Senders) == 0 {
		return errors.New("phone-api: Bot or Senders is required")
	}
	for i, s := range c.Senders {
		if s.Name == "" || s.Name == telegram || s.Label == "" || s.Send == nil || slices.ContainsFunc(c.Senders[:i], func(o Sender) bool { return o.Name == s.Name }) {
			return fmt.Errorf("phone-api: sender %q needs its own Name, a Label and Send", s.Name)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := m.table.Sync(ctx); err != nil {
		return fmt.Errorf("phone-api: %w", err)
	}
	group := c.Router.Group(c.Prefix)
	group.GET("/page.js", func(g *gin.Context) {
		g.Header("Cache-Control", "no-cache")
		g.Header("X-Content-Type-Options", "nosniff")
		g.Data(http.StatusOK, "text/javascript; charset=utf-8", pageScript)
	})
	group.POST("/start", m.handleStart)
	group.POST("/check", m.handleCheck)
	if c.Bot != nil {
		c.Bot.On(m.receive)
	}
	return nil
}

// Name [Public]: "phone", for auth-api.
func (m *Module) Name() string { return "phone" }

// Label [Public]: text of the button.
func (m *Module) Label() string { return m.text("Continue with phone number") }

// UsesState [Public]: the sign-in ends in the browser where it started.
func (m *Module) UsesState() bool { return true }

// text [Private]: returns the word of Config.Text.
func (m *Module) text(word string) string {
	if own := m.config.Text[word]; own != "" {
		return own
	}
	return word
}

// StartHTML [Public]: returns the page.
func (m *Module) StartHTML(callback string) string {
	path := ""
	if group, ok := m.config.Router.(interface{ BasePath() string }); ok {
		path = strings.TrimRight(group.BasePath(), "/")
	}
	senders := []Sender{}
	for _, s := range m.config.Senders {
		senders = append(senders, Sender{Name: s.Name, Label: m.text(s.Label)})
	}
	var out strings.Builder
	if err := page.Execute(&out, map[string]any{"T": m.text, "Callback": callback, "API": path + m.config.Prefix, "Telegram": m.config.Bot != nil, "Senders": senders}); err != nil {
		m.config.Logger.Error("phone-api: page", "error", err)
	}
	return out.String()
}

// VerifyCallback [Public]: returns the person of a finished login, once.
func (m *Module) VerifyCallback(values url.Values) (authapi.ExternalUser, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	token := values.Get("token")
	if token == "" {
		return authapi.ExternalUser{}, errors.New("phone-api: no token")
	}
	found, err := m.table.Find(ctx, "WHERE token = ? AND created_at > ?", hash(token), since(2*codeTime))
	if err != nil {
		return authapi.ExternalUser{}, err
	}
	if len(found) == 0 {
		return authapi.ExternalUser{}, errors.New("phone-api: the token is too old or used")
	}
	n, err := m.table.Exec(ctx, "UPDATE {t} SET token = '' WHERE id = ? AND token = ?", found[0].ID, found[0].Token)
	if err != nil || n != 1 {
		return authapi.ExternalUser{}, errors.Join(errors.New("phone-api: the token is used"), err)
	}
	// Never the number as the name, other people see it.
	return authapi.ExternalUser{Provider: m.Name(), Subject: found[0].Phone, Username: "user-" + strings.ToLower(rand.Text()[:8])}, nil
}

var notDigit = regexp.MustCompile(`[^0-9]`)

// Number [Public]: "012 345 678" -> "+85512345678".
func (m *Module) Number(text string) (string, error) {
	text = strings.TrimSpace(text)
	digits := notDigit.ReplaceAllString(text, "")
	switch {
	case strings.HasPrefix(text, "+"):
	case strings.HasPrefix(digits, "00"):
		digits = digits[2:]
	case strings.HasPrefix(digits, "0"):
		digits = m.config.Country + digits[1:]
	case strings.HasPrefix(digits, m.config.Country) && len(digits) > 9:
	default:
		digits = m.config.Country + digits
	}
	// +855 (0)12 345 678
	if strings.HasPrefix(digits, m.config.Country+"0") {
		digits = m.config.Country + digits[len(m.config.Country)+1:]
	}
	if len(digits) < 9 || len(digits) > 15 || digits[0] == '0' {
		return "", &Error{http.StatusBadRequest, "this phone number is not right"}
	}
	return "+" + digits, nil
}

// Start [Public]: starts a login; "telegram" returns a link to the bot, other ways send the code.
func (m *Module) Start(ctx context.Context, way, phone, ip string) (id, link string, err error) {
	l := login{ID: rand.Text(), Way: way, IP: ip, CreatedAt: time.Now().UnixMilli()}
	if _, err := m.table.Exec(ctx, "DELETE FROM {t} WHERE created_at < ?", since(25*time.Hour)); err != nil {
		return "", "", err
	}
	perIP := func(tx dbtable.Conn) error { return m.limit(ctx, tx, perAddress, time.Hour, "ip = ?", ip) }
	if way == telegram && m.config.Bot != nil {
		bot, err := m.config.Bot.Name(ctx)
		if err != nil {
			return "", "", err
		}
		return l.ID, "https://t.me/" + bot + "?start=login_" + l.ID, m.save(ctx, l, perIP)
	}
	i := slices.IndexFunc(m.config.Senders, func(s Sender) bool { return s.Name == way })
	if i < 0 {
		return "", "", &Error{http.StatusBadRequest, "choose how to get the code"}
	}
	if l.Phone, err = m.Number(phone); err != nil {
		return "", "", err
	}
	if !slices.ContainsFunc(m.config.Countries, func(code string) bool { return code == "*" || strings.HasPrefix(l.Phone, "+"+code) }) {
		return "", "", &Error{http.StatusBadRequest, "we cannot send a code to this country"}
	}
	code, err := newCode()
	if err != nil {
		return "", "", err
	}
	l.Code = hash(l.ID + code)
	// Saved first, so a failed message counts too.
	if err := m.save(ctx, l, perIP, func(tx dbtable.Conn) error {
		return errors.Join(m.limit(ctx, tx, perPhone, time.Hour, "phone = ? AND way <> 'telegram'", l.Phone), m.limit(ctx, tx, m.config.MaxPerDay, 24*time.Hour, "way <> ?", telegram))
	}); err != nil {
		return "", "", err
	}
	if err := m.config.Senders[i].Send(ctx, l.Phone, code); err != nil {
		m.config.Logger.Error("phone-api: send the code", "way", way, "error", err)
		return "", "", &Error{http.StatusBadGateway, "the code was not sent, try another way"}
	}
	return l.ID, "", nil
}

// save [Private]: saves a new login when all limits allow it, one at a time.
func (m *Module) save(ctx context.Context, l login, limits ...func(tx dbtable.Conn) error) error {
	return dbtable.Locked(ctx, m.config.DB, m.config.Dialect, m.table.Name, func(tx dbtable.Conn) error {
		for _, limit := range limits {
			if err := limit(tx); err != nil {
				return err
			}
		}
		return m.table.In(tx).Insert(ctx, l)
	})
}

// limit [Private]: refuses more than most logins in the time.
func (m *Module) limit(ctx context.Context, tx dbtable.Conn, most int, in time.Duration, where string, value any) error {
	last, err := m.table.In(tx).Find(ctx, "WHERE "+where+" AND created_at > ? LIMIT ?", value, since(in), most)
	if err == nil && len(last) >= most {
		err = &Error{http.StatusTooManyRequests, "too many codes, try again later"}
	}
	return err
}

// Check [Public]: compares the code and returns the token for the callback of auth-api.
func (m *Module) Check(ctx context.Context, id, code string) (string, error) {
	// Counted before the look, so many tries at the same time do not help.
	n, err := m.table.Exec(ctx, "UPDATE {t} SET tries = tries + 1 WHERE id = ? AND code <> '' AND tries < ? AND created_at > ?", id, maxTries, since(codeTime))
	if err != nil {
		return "", err
	}
	if n != 1 {
		return "", &Error{http.StatusGone, "this code is not valid any more, start again"}
	}
	found, err := m.table.Find(ctx, "WHERE id = ?", id)
	if err != nil {
		return "", err
	}
	want := hash(id + notDigit.ReplaceAllString(code, ""))
	if len(found) == 0 || subtle.ConstantTimeCompare([]byte(found[0].Code), []byte(want)) != 1 {
		return "", &Error{http.StatusBadRequest, "wrong code"}
	}
	token := rand.Text()
	n, err = m.table.Exec(ctx, "UPDATE {t} SET token = ?, code = '' WHERE id = ? AND code = ?", hash(token), id, want)
	if err == nil && n != 1 {
		err = &Error{http.StatusGone, "this code is used, start again"}
	}
	return token, err
}

// receive [Private]: asks for the number after "/start login_ID", then sends the code.
func (m *Module) receive(ctx context.Context, in telegramapi.Message) (bool, error) {
	id, isLogin := strings.CutPrefix(in.Text, "/start login_")
	if !in.Private || !isLogin && in.Phone == "" {
		return false, nil
	}
	send := func(text string, keyboard any) (bool, error) {
		if err := m.config.Bot.Call(ctx, "sendMessage", map[string]any{"chat_id": in.Chat, "text": text, "reply_markup": keyboard}, nil); err != nil {
			m.config.Logger.Warn("phone-api: Telegram answer", "error", err)
		}
		return true, nil
	}
	if isLogin {
		n, err := m.table.Exec(ctx, "UPDATE {t} SET chat = ? WHERE id = ? AND way = ? AND phone = '' AND created_at > ?", in.Chat, id, telegram, since(codeTime))
		if err != nil {
			return true, err
		}
		if n != 1 {
			return send(m.text("This link is not valid any more. Open the page and press the button again."), nil)
		}
		return send(m.config.Name+": "+m.text("press the button below to share your phone number."), map[string]any{
			"keyboard": [][]map[string]any{{{"text": m.text("Share my phone number"), "request_contact": true}}}, "resize_keyboard": true, "one_time_keyboard": true})
	}
	open, err := m.table.Find(ctx, "WHERE chat = ? AND phone = '' AND created_at > ? ORDER BY created_at DESC LIMIT 1", in.Chat, since(codeTime))
	if err != nil || len(open) == 0 {
		return false, err
	}
	code, err := newCode()
	if err != nil {
		return true, err
	}
	if _, err := m.table.Exec(ctx, "UPDATE {t} SET phone = ?, code = ? WHERE id = ?", in.Phone, hash(open[0].ID+code), open[0].ID); err != nil {
		return true, err
	}
	// The code goes to the page where the login started: a stranger who sent the link cannot use it.
	return send(m.config.Name+": "+code+"\n"+m.text("Write this code on the page. Never give it to anybody."), map[string]any{"remove_keyboard": true})
}

// newCode [Private]: returns 6 random digits.
func newCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n), nil
}

// hash [Private]: SHA-256 as text.
func hash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// since [Private]: returns the time before d in milliseconds.
func since(d time.Duration) int64 { return time.Now().Add(-d).UnixMilli() }

// body [Private]: reads JSON; the type keeps forms of other websites out.
func body(c *gin.Context, into any) bool {
	c.Header("Cache-Control", "no-store")
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4<<10)
	if c.ContentType() != "application/json" || c.ShouldBindJSON(into) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid JSON body"})
		return false
	}
	return true
}

// answer [Private]: writes the value, or the error.
func (m *Module) answer(c *gin.Context, value any, err error) {
	var refused *Error
	switch {
	case errors.As(err, &refused):
		c.JSON(refused.Status, gin.H{"error": m.text(refused.Message)})
	case err != nil:
		m.config.Logger.Error("phone-api: "+c.FullPath(), "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": m.text("something went wrong, try again")})
	default:
		c.JSON(http.StatusOK, value)
	}
}

// handleStart [Route]: POST /api/phone/start
func (m *Module) handleStart(c *gin.Context) {
	var in struct{ Way, Phone string }
	if body(c, &in) {
		id, link, err := m.Start(c.Request.Context(), in.Way, in.Phone, c.ClientIP())
		m.answer(c, gin.H{"id": id, "link": link}, err)
	}
}

// handleCheck [Route]: POST /api/phone/check
func (m *Module) handleCheck(c *gin.Context) {
	var in struct{ ID, Code string }
	if body(c, &in) {
		token, err := m.Check(c.Request.Context(), in.ID, in.Code)
		m.answer(c, gin.H{"token": token}, err)
	}
}
