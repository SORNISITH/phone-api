package phoneapi

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Gateway [Public]: sends codes with the Telegram Gateway, paid per code; token from gateway.telegram.org.
func Gateway(token string) Sender { return gateway(token, "https://gatewayapi.telegram.org") }

// gateway [Private]: Gateway with another address.
func gateway(token, api string) Sender {
	return Sender{Name: "gateway", Label: "Telegram message", Send: func(ctx context.Context, phone, code string) error {
		var out struct {
			OK    bool   `json:"ok"`
			Error string `json:"error"`
		}
		status, err := post(ctx, api+"/sendVerificationMessage", token, map[string]any{"phone_number": phone, "code": code, "ttl": int(codeTime.Seconds())}, &out)
		if err == nil && !out.OK {
			err = fmt.Errorf("telegram gateway %d: %s", status, out.Error)
		}
		return err
	}}
}

// WhatsAppConfig [Public]: WhatsApp Business settings.
type WhatsAppConfig struct {
	Token    string // access token
	PhoneID  string // "1234567890", ID of your business number
	Template string // "login_code", an approved template of the type authentication
	Lang     string // "en_US" (default)
	API      string // "https://graph.facebook.com/v23.0" (default)
}

// WhatsApp [Public]: sends codes with WhatsApp, paid per message.
func WhatsApp(config WhatsAppConfig) Sender {
	return Sender{Name: "whatsapp", Label: "WhatsApp", Send: func(ctx context.Context, phone, code string) error {
		if config.Token == "" || config.PhoneID == "" || config.Template == "" {
			return errors.New("whatsapp: Token, PhoneID and Template are required")
		}
		value := []map[string]any{{"type": "text", "text": code}}
		message := map[string]any{
			"messaging_product": "whatsapp", "to": strings.TrimPrefix(phone, "+"), "type": "template",
			"template": map[string]any{
				"name": config.Template, "language": map[string]string{"code": cmp.Or(config.Lang, "en_US")},
				"components": []map[string]any{
					{"type": "body", "parameters": value},
					{"type": "button", "sub_type": "url", "index": "0", "parameters": value},
				},
			},
		}
		var out struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		status, err := post(ctx, cmp.Or(config.API, "https://graph.facebook.com/v23.0")+"/"+config.PhoneID+"/messages", config.Token, message, &out)
		if err == nil && status != http.StatusOK {
			err = fmt.Errorf("whatsapp %d: %s", status, out.Error.Message)
		}
		return err
	}}
}

// post [Private]: sends JSON and reads the JSON answer.
func post(ctx context.Context, address, token string, in, out any) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	data, err := json.Marshal(in)
	if err != nil {
		return 0, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(data))
	if err != nil {
		return 0, err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(out); err != nil {
		return response.StatusCode, fmt.Errorf("answer %d: %w", response.StatusCode, err)
	}
	return response.StatusCode, nil
}
