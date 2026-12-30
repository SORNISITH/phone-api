# phone-api: Login with a phone number, without SMS

**[Example](https://sornisith.github.io/example/phone-api)**

People sign in with their phone number. Free: they share the number with your Telegram bot. Paid: a code by Telegram Gateway, WhatsApp or your own sender.

## Configuration

```go
bot := telegramapi.New(telegramapi.Config{Token: os.Getenv("TELEGRAM_BOT_TOKEN"), DB: db.DB, Dialect: string(db.Dialect)})
phone := phoneapi.New(phoneapi.Config{Router: r, DB: db.DB, Dialect: string(db.Dialect), Name: "Sok Shop", Bot: bot})
err := phone.Init()
err = bot.Init()

authapi.Config{Providers: []authapi.Provider{phone}} // button "Continue with phone number"
```

### Config

| Field | Type | Default |
| --- | --- | --- |
| `Router` | `gin.IRouter` | required |
| `DB` | `*sql.DB` | required |
| `Bot` | `*telegramapi.Module` | none; this or `Senders` is required |
| `Senders` | `[]phoneapi.Sender` | none; `phoneapi.Gateway(token)`, `phoneapi.WhatsApp(config)` or your own |
| `Name` | `string` | name of your app in the message |
| `Country` | `string` | `"855"`, for numbers such as `012 345 678` |
| `Countries` | `[]string` | only `Country`; countries that get paid codes, `"*"` = all |
| `MaxPerDay` | `int` | `500` paid codes of the whole app in 24 hours |
| `Text` | `map[string]string` | English; words of the page |
| `Dialect` | `string` | `"sqlite"`, `"postgres"`, `"mysql"` |
| `Table` | `string` | `"nz_phone_logins"` |
| `Prefix` | `string` | `"/api/phone"` |
| `Logger` | `*slog.Logger` | `slog.Default()` |

## Custom

```go
phoneapi.Config{Senders: []phoneapi.Sender{
	phoneapi.Gateway(os.Getenv("TELEGRAM_GATEWAY_TOKEN")),
	phoneapi.WhatsApp(phoneapi.WhatsAppConfig{Token: token, PhoneID: "1234567890", Template: "login_code"}),
	{Name: "sms", Label: "SMS", Send: func(ctx context.Context, phone, code string) error { return mySMS(phone, code) }},
}}
```

## API

- `phoneapi.New(config Config) *Module`, `(m *Module) Init() error`
- `phoneapi.Gateway(token) Sender`, `phoneapi.WhatsApp(WhatsAppConfig) Sender`
- `Start(ctx, way, phone, ip) (id, link string, err error)`, `Check(ctx, id, code) (token string, err error)`
- `Number(text) (string, error)`: `"012 345 678"` becomes `"+85512345678"`
- `Name`, `Label`, `StartHTML`, `UsesState`, `VerifyCallback`: called by `auth-api`

## Endpoints

| Method | Path | Returns |
| --- | --- | --- |
| `GET` | `/api/phone/page.js` | script of the page |
| `POST` | `/api/phone/start` `{"way": "whatsapp", "phone": "012 345 678"}` | `{"id": "", "link": ""}`; `429` too many |
| `POST` | `/api/phone/check` `{"id": "", "code": "123456"}` | token for the login; `400` wrong code |

## Prices

| Way | Price | Needs |
| --- | --- | --- |
| `Bot` | free | a Telegram bot from [@BotFather](https://t.me/BotFather) |
| `Gateway` | [$0.01 for a code, money back when it does not arrive](https://core.telegram.org/gateway) | an account at gateway.telegram.org, the person has Telegram |
| `WhatsApp` | [paid per message, different for each country](https://developers.facebook.com/documentation/business-messaging/whatsapp/pricing) | a WhatsApp Business account and an approved template of the type authentication |

## Limits

- The number is a new account. It cannot be linked to an account that already has an email.
- Who gets an old number from the phone company can open the old account. Do not use the number alone for money.
- `MaxPerDay` stops robots that cost you money; over it only the free way works.
- Behind a proxy set `SetTrustedProxies`, or the limits see one visitor.
