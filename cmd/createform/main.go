// Command createform parses the Avito "подать объявление" (create ad) form.
//
// It authenticates with cookies (Avito blocks /additem without login), walks the
// category wizard (default Транспорт → Автомобили → Новый), and dumps every form
// field — label, form name, type, options — as JSON.
//
// Usage:
//
//	go run ./cmd/createform                         # -> create_cars.json
//	go run ./cmd/createform -path "Транспорт>Автомобили>С пробегом"
//	go run ./cmd/createform -cookies cookies.txt -o create_cars.json
//
// Cookies: paste your logged-in avito.ru cookie header into cookies.txt (see README).
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

//go:embed extract_create.js
var extractJS string

type Option struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

type Field struct {
	Label       string   `json:"label"`
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	Required    bool     `json:"required"`
	Placeholder string   `json:"placeholder,omitempty"`
	Options     []Option `json:"options"`
}

type Result struct {
	URL          string    `json:"url"`
	CategoryPath []string  `json:"category_path"`
	ExtractedAt  time.Time `json:"extracted_at"`
	Count        int       `json:"count"`
	Fields       []Field   `json:"fields"`
}

func main() {
	cookiesFile := flag.String("cookies", "cookies.txt", "file with the avito.ru cookie header")
	pathArg := flag.String("path", "Транспорт>Автомобили>Новый", "category wizard path, '>'-separated")
	out := flag.String("o", "create_cars.json", "output JSON file")
	headless := flag.Bool("headless", false, "run Chrome headless")
	flag.Parse()

	raw, err := os.ReadFile(*cookiesFile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot read cookies file %q: %v\n", *cookiesFile, err)
		os.Exit(1)
	}
	steps := strings.Split(*pathArg, ">")
	for i := range steps {
		steps[i] = strings.TrimSpace(steps[i])
	}

	fields, err := scrape(string(raw), steps, *headless)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}

	res := Result{
		URL:          "https://www.avito.ru/additem",
		CategoryPath: steps,
		ExtractedAt:  time.Now(),
		Count:        len(fields),
		Fields:       fields,
	}
	data, _ := json.MarshalIndent(res, "", "  ")
	if err := os.WriteFile(*out, data, 0644); err != nil {
		fmt.Fprintln(os.Stderr, "write:", err)
		os.Exit(1)
	}
	fmt.Printf("parsed %d fields for [%s] -> %s\n", len(fields), strings.Join(steps, " > "), *out)
}

func scrape(cookieHeader string, steps []string, headless bool) ([]Field, error) {
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.Flag("headless", headless),
		chromedp.Flag("disable-blink-features", "AutomationControlled"),
		chromedp.Flag("lang", "ru-RU"),
		chromedp.UserAgent("Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/149.0.0.0 Safari/537.36"),
		chromedp.WindowSize(1440, 900),
	)
	allocCtx, cancel := chromedp.NewExecAllocator(context.Background(), opts...)
	defer cancel()
	ctx, cancel := chromedp.NewContext(allocCtx)
	defer cancel()
	ctx, cancel = context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()

	actions := []chromedp.Action{
		network.Enable(),
		setCookies(cookieHeader),
		chromedp.ActionFunc(func(ctx context.Context) error {
			_, _, _, _, err := page.Navigate("https://www.avito.ru/additem").Do(ctx)
			return err
		}),
		chromedp.Sleep(10 * time.Second),
	}
	for _, label := range steps {
		actions = append(actions, clickWizard(label), chromedp.Sleep(4*time.Second))
	}
	// let the form settle after the last category pick
	actions = append(actions, chromedp.Sleep(4*time.Second))

	var rawJSON string
	actions = append(actions, chromedp.Evaluate(extractJS, &rawJSON))

	if err := chromedp.Run(ctx, actions...); err != nil {
		return nil, fmt.Errorf("browser run: %w", err)
	}

	var fields []Field
	if err := json.Unmarshal([]byte(rawJSON), &fields); err != nil {
		return nil, fmt.Errorf("parse extractor output: %w (raw: %.200s)", err, rawJSON)
	}
	if len(fields) == 0 {
		return nil, fmt.Errorf("no fields found — check that cookies are valid (logged in) and the category path is correct")
	}
	return fields, nil
}

// setCookies installs each "name=value" pair from a raw cookie header onto .avito.ru.
func setCookies(header string) chromedp.Action {
	return chromedp.ActionFunc(func(ctx context.Context) error {
		for _, pair := range strings.Split(strings.TrimSpace(header), ";") {
			pair = strings.TrimSpace(pair)
			eq := strings.Index(pair, "=")
			if eq <= 0 {
				continue
			}
			name := strings.TrimSpace(pair[:eq])
			val := pair[eq+1:]
			if err := network.SetCookie(name, val).
				WithDomain(".avito.ru").WithPath("/").Do(ctx); err != nil {
				return err
			}
		}
		return nil
	})
}

// clickWizard clicks the category-wizard button whose text contains `label`.
func clickWizard(label string) chromedp.Action {
	js := `(function(){
		var bs=Array.from(document.querySelectorAll('[data-marker="category-wizard/button"]'));
		var want=` + jsString(strings.ToLower(label)) + `;
		var b=bs.find(function(e){return (e.textContent||'').toLowerCase().indexOf(want)>=0;});
		if(b){b.click();return 'ok';}
		return 'MISS:'+bs.map(function(e){return e.textContent.trim();}).join('|');
	})()`
	return chromedp.ActionFunc(func(ctx context.Context) error {
		var r string
		if err := chromedp.Evaluate(js, &r).Do(ctx); err != nil {
			return err
		}
		if strings.HasPrefix(r, "MISS:") {
			return fmt.Errorf("wizard step %q not found; available: %s", label, strings.TrimPrefix(r, "MISS:"))
		}
		return nil
	})
}

func jsString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
