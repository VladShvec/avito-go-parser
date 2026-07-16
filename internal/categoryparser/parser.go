package categoryparser

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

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

func ScrapeContext(ctx context.Context, url string, headless bool, wait time.Duration) ([]Filter, error) {
	extractJS, expandJS, err := loadScripts()
	if err != nil {
		return nil, err
	}
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.Flag("headless", headless),
		chromedp.Flag("disable-blink-features", "AutomationControlled"),
		chromedp.Flag("lang", "ru-RU"),
		chromedp.UserAgent("Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36"),
		chromedp.WindowSize(1440, 900),
	)
	allocCtx, cancel := chromedp.NewExecAllocator(ctx, opts...)
	defer cancel()
	ctx, cancel = chromedp.NewContext(allocCtx)
	defer cancel()

	var raw string
	err = chromedp.Run(ctx,
		chromedp.ActionFunc(func(ctx context.Context) error {
			_, _, _, _, err := page.Navigate(url).Do(ctx)
			return err
		}),
		chromedp.WaitVisible(`[data-marker="search-filters"]`, chromedp.ByQuery),
		chromedp.Sleep(wait),
		expandAll(8, expandJS),
		openMultiselects(),
		expandAll(8, expandJS),
		chromedp.Evaluate(extractJS, &raw),
	)
	if err != nil {
		return nil, fmt.Errorf("browser run: %w", err)
	}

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

func loadScripts() (string, string, error) {
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		return "", "", fmt.Errorf("resolve category parser source path")
	}
	dir := filepath.Dir(filepath.Dir(source))
	extract, err := os.ReadFile(filepath.Join(dir, "extract.js"))
	if err != nil {
		return "", "", fmt.Errorf("read extract.js: %w", err)
	}
	expand, err := os.ReadFile(filepath.Join(dir, "expand.js"))
	if err != nil {
		return "", "", fmt.Errorf("read expand.js: %w", err)
	}
	return string(extract), string(expand), nil
}

func openMultiselects() chromedp.Action {
	return chromedp.ActionFunc(func(ctx context.Context) error {
		var markers []string
		const js = `Array.from(document.querySelectorAll('[data-marker$="/multiselect-outline-input"],[data-marker$="/multiselect-input"]')).map(function(e){return e.getAttribute('data-marker');})`
		if err := chromedp.Evaluate(js, &markers).Do(ctx); err != nil {
			return err
		}
		for _, marker := range markers {
			clickCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
			_ = chromedp.Run(clickCtx,
				chromedp.Click(`[data-marker="`+marker+`"]`, chromedp.ByQuery),
				chromedp.Sleep(time.Second),
			)
			cancel()
		}
		return nil
	})
}

func expandAll(rounds int, expandJS string) chromedp.Action {
	return chromedp.ActionFunc(func(ctx context.Context) error {
		for i := 0; i < rounds; i++ {
			var clicked int
			if err := chromedp.Evaluate(expandJS, &clicked).Do(ctx); err != nil {
				return err
			}
			if clicked == 0 {
				return nil
			}
			if err := chromedp.Sleep(time.Second).Do(ctx); err != nil {
				return err
			}
		}
		return nil
	})
}
