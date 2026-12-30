// Demo of phone-api: go run ./example, then open http://127.0.0.1:8094
package main

import (
	"context"
	"database/sql"
	_ "embed"
	"html/template"
	"log"
	"net/http"
	"sync"

	phoneapi "github.com/SORNISITH/phone-api"
	themeui "github.com/SORNISITH/theme-ui"
	"github.com/gin-gonic/gin"
	_ "modernc.org/sqlite"
)

//go:embed index.html
var pageText string

var page = template.Must(template.New("page").Parse(pageText))

// check [Private]: stops the demo on a setup error.
func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func main() {
	db, err := sql.Open("sqlite", ":memory:")
	check(err)
	db.SetMaxOpenConns(1)

	var mu sync.Mutex
	var sent []gin.H

	r := gin.New()
	check(themeui.New(themeui.Config{Router: r, Pick: func(c *gin.Context) themeui.Theme {
		name, _ := c.Cookie("theme")
		theme, _ := themeui.Find(name)
		return theme
	}}).Init())
	r.GET("/", func(c *gin.Context) {
		if name, set := c.GetQuery("theme"); set {
			if theme, ok := themeui.Find(name); ok {
				c.SetCookie("theme", theme.Name, 0, "/", "", false, true)
			} else {
				c.SetCookie("theme", "", -1, "/", "", false, true)
			}
			c.Redirect(http.StatusSeeOther, "/")
			return
		}
		name, _ := c.Cookie("theme")
		theme, _ := themeui.Find(name)
		c.Header("Content-Type", "text/html; charset=utf-8")
		if err := page.Execute(c.Writer, gin.H{"Themes": themeui.Themes, "Theme": theme}); err != nil {
			log.Print(err)
		}
	})

	phone := phoneapi.New(phoneapi.Config{
		Router: r, DB: db, Dialect: "sqlite", Name: "Demo Shop",
		Senders: []phoneapi.Sender{{
			Name:  "demo",
			Label: "Demo SMS",
			Send: func(_ context.Context, number, code string) error {
				mu.Lock()
				defer mu.Unlock()
				sent = append(sent, gin.H{"phone": number, "code": code})
				return nil
			},
		}},
	})
	check(phone.Init())
	r.GET("/demo/sent", func(c *gin.Context) {
		mu.Lock()
		defer mu.Unlock()
		c.JSON(http.StatusOK, sent)
	})
	check(r.Run("127.0.0.1:8094"))
}
