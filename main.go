// avito-go-parser opens an Avito category listing page in a real (headful) Chrome,
// waits for the filter panel to render, and prints the available search filters as JSON.
//
// Avito blocks plain HTTP clients ("Доступ ограничен: проблема с IP"), so a real
// browser is required. Usage:
//
//	go run .                       # Astrakhan cars (default)
//	go run . -url https://www.avito.ru/moskva/avtomobili
//	go run . -o filters.json       # also write to file
//	go run . -headless             # try headless (may be blocked more often)
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

//go:embed internal/extract.js
var extractJS string

//go:embed internal/expand.js
var expandJS string

type Option struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

type Filter struct {
	ParamID string   `json:"param_id"`
	Label   string   `json:"label"`
	Type    string   `json:"type"`
	Options []Option `json:"options"`
}

type Result struct {
	URL         string    `json:"url"`
	ExtractedAt time.Time `json:"extracted_at"`
	Count       int       `json:"count"`
	Filters     []Filter  `json:"filters"`
}

func main() {
	url := flag.String("url", "https://www.avito.ru/astrahan/avtomobili", "Avito category page URL")
	out := flag.String("o", "", "write JSON to this file in addition to stdout")
	headless := flag.Bool("headless", false, "run Chrome headless (Avito blocks this more often)")
	wait := flag.Duration("wait", 12*time.Second, "how long to wait for filters to render")
	flag.Parse()

	filters, err := scrape(*url, *headless, *wait)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}

	res := Result{URL: *url, ExtractedAt: time.Now(), Count: len(filters), Filters: filters}
	data, _ := json.MarshalIndent(res, "", "  ")
	fmt.Println(string(data))
	if *out != "" {
		if err := os.WriteFile(*out, data, 0644); err != nil {
			fmt.Fprintln(os.Stderr, "warning: could not write file:", err)
		} else {
			fmt.Fprintln(os.Stderr, "wrote", *out)
		}
	}
}

func scrape(url string, headless bool, wait time.Duration) ([]Filter, error) {
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.Flag("headless", headless),
		chromedp.Flag("disable-blink-features", "AutomationControlled"),
		chromedp.Flag("lang", "ru-RU"),
		chromedp.UserAgent("Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36"),
		chromedp.WindowSize(1440, 900),
	)

	allocCtx, cancel := chromedp.NewExecAllocator(context.Background(), opts...)
	defer cancel()
	ctx, cancel := chromedp.NewContext(allocCtx)
	defer cancel()
	ctx, cancel = context.WithTimeout(ctx, wait+60*time.Second)
	defer cancel()

	var raw string
	err := chromedp.Run(ctx,
		// Low-level navigate: Avito's `load` event may never fire, so don't wait for it.
		chromedp.ActionFunc(func(ctx context.Context) error {
			_, _, _, _, err := page.Navigate(url).Do(ctx)
			return err
		}),
		chromedp.WaitVisible(`[data-marker="search-filters"]`, chromedp.ByQuery),
		chromedp.Sleep(wait),
		// Reveal hidden options: expand "Показать ещё" lists (brand country, transmission,
		// options) and open multiselects (brands) so their choices render.
		expandAll(6),
		openMultiselects(),
		openOptionsModal(),
		chromedp.Evaluate(extractJS, &raw),
	)
	if err != nil {
		return nil, fmt.Errorf("browser run: %w", err)
	}

	// The extractor returns either a filter array or an {error:...} object.
	var probe struct {
		Error string `json:"error"`
	}
	if json.Unmarshal([]byte(raw), &probe) == nil && probe.Error != "" {
		return nil, fmt.Errorf("extractor: %s", probe.Error)
	}
	var filters []Filter
	if err := json.Unmarshal([]byte(raw), &filters); err != nil {
		return nil, fmt.Errorf("parse extractor output: %w (raw: %.200s)", err, raw)
	}
	return filters, nil
}

// openOptionsModal clicks the "Все опции" button in the equipment ("Опции") section,
// which opens a modal listing dozens of equipment params. A synthetic click works here.
func openOptionsModal() chromedp.Action {
	const js = `(function(){
		var C=document.querySelector('[data-marker="search-filters"]');
		if(!C) return "no-container";
		var h=Array.from(C.querySelectorAll('[class*="header-xm"]'))
			.find(function(e){return (e.textContent||"").trim()==="Опции";});
		if(!h) return "no-header";
		var b=h;
		for(var i=0;i<6 && b.parentElement && b.parentElement!==C;i++) b=b.parentElement;
		var btn=Array.from(b.querySelectorAll('a,button,[role="button"]'))
			.find(function(e){return /все опции/i.test(e.textContent||"");});
		if(!btn) return "no-button";
		btn.click();
		return "clicked";
	})()`
	return chromedp.ActionFunc(func(ctx context.Context) error {
		var status string
		if err := chromedp.Evaluate(js, &status).Do(ctx); err != nil {
			return err
		}
		if status == "clicked" {
			return chromedp.Sleep(3 * time.Second).Do(ctx)
		}
		return nil // section may be absent on non-car categories; not fatal
	})
}

// openMultiselects clicks each multiselect field (e.g. Марка) with a real mouse
// event so its option panel renders. A synthetic el.click() doesn't open them.
func openMultiselects() chromedp.Action {
	return chromedp.ActionFunc(func(ctx context.Context) error {
		var markers []string
		if err := chromedp.Evaluate(
			`Array.from(document.querySelectorAll('[data-marker$="/multiselect-outline-input"]')).map(function(e){return e.getAttribute('data-marker');})`,
			&markers,
		).Do(ctx); err != nil {
			return err
		}
		for _, m := range markers {
			sel := `[data-marker="` + m + `"]`
			// Best-effort: a field may be offscreen or already handled; don't fail the run.
			clickCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
			_ = chromedp.Run(clickCtx,
				chromedp.Click(sel, chromedp.ByQuery),
				chromedp.Sleep(2*time.Second),
			)
			cancel()
		}
		return nil
	})
}

// expandAll runs the expander script up to `rounds` times, stopping early once a
// round clicks nothing new (all expandable controls are open). Each round gives
// freshly-revealed controls a moment to render before the next pass.
func expandAll(rounds int) chromedp.Action {
	return chromedp.ActionFunc(func(ctx context.Context) error {
		for i := 0; i < rounds; i++ {
			var clicked int
			if err := chromedp.Evaluate(expandJS, &clicked).Do(ctx); err != nil {
				return err
			}
			if clicked == 0 {
				break
			}
			if err := chromedp.Sleep(1500 * time.Millisecond).Do(ctx); err != nil {
				return err
			}
		}
		return nil
	})
}
