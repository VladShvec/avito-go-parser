// Command laptops parses an Avito laptops ("Ноутбуки") category listing page and prints
// the available search filters as JSON. It is a focused variant of the electronics
// parser, defaulting to the Astrakhan laptops category.
//
// Avito blocks plain HTTP clients ("Доступ ограничен: проблема с IP"), so a real
// (headful) Chrome is required. Usage:
//
//	go run ./cmd/laptops                                   # Astrakhan laptops (default)
//	go run ./cmd/laptops -url https://www.avito.ru/moskva/noutbuki
//	go run ./cmd/laptops -o laptops_filters.json
//	go run ./cmd/laptops -full=false                       # skip fully scrolling multiselects
//
// Unlike the phones parser there is no per-brand model drill-down: on laptops the Модель
// dropdown is a flat catalogue that is NOT filtered by the selected manufacturer, so we
// simply harvest every multiselect (Производитель, Модель, Процессор, Видеокарта, …) as
// its own complete, flat list by scrolling each one to the very end.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

//go:embed extract.js
var extractJS string

//go:embed expand.js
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

type config struct {
	url      string
	category string
	headless bool
	wait     time.Duration
	timeout  time.Duration
	full     bool
}

func main() {
	var c config
	flag.StringVar(&c.url, "url", "https://www.avito.ru/astrahan/noutbuki", "Avito laptops landing page URL")
	flag.StringVar(&c.category, "category", "", "left-sidebar subcategory to click (empty = stay on -url); noutbuki is already a leaf category so usually empty")
	out := flag.String("o", "laptops_filters.json", "write JSON to this file in addition to stdout")
	flag.BoolVar(&c.headless, "headless", false, "run Chrome headless (Avito blocks this more often)")
	flag.DurationVar(&c.wait, "wait", 12*time.Second, "how long to wait for the filters to render")
	flag.DurationVar(&c.timeout, "timeout", 0, "overall time budget (0 = unlimited; some lists have thousands of options)")
	flag.BoolVar(&c.full, "full", true, "fully scroll every multiselect to harvest all options (Производитель, Модель, Процессор, …)")
	flag.Parse()

	filters, finalURL, err := scrape(c)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}

	res := Result{URL: finalURL, ExtractedAt: time.Now(), Count: len(filters), Filters: filters}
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

func scrape(c config) ([]Filter, string, error) {
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.Flag("headless", c.headless),
		chromedp.Flag("disable-blink-features", "AutomationControlled"),
		chromedp.Flag("lang", "ru-RU"),
		chromedp.UserAgent("Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36"),
		chromedp.WindowSize(1440, 900),
	)

	allocCtx, cancel := chromedp.NewExecAllocator(context.Background(), opts...)
	defer cancel()
	ctx, cancel := chromedp.NewContext(allocCtx)
	defer cancel()
	// Some lists have thousands of options, so default to no deadline. -timeout can cap it.
	if c.timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, c.timeout)
		defer cancel()
	}

	// Load the category page and extract the filter skeleton.
	var raw, finalURL string
	err := chromedp.Run(ctx,
		// Low-level navigate: Avito's `load` event may never fire, so don't wait for it.
		chromedp.ActionFunc(func(ctx context.Context) error {
			_, _, _, _, err := page.Navigate(c.url).Do(ctx)
			return err
		}),
		chromedp.WaitVisible(`[data-marker="search-filters"]`, chromedp.ByQuery),
		chromedp.Sleep(c.wait),
		clickSidebarCategory(c.category),
		expandAll(6),
		openMultiselects(),
		chromedp.Evaluate(extractJS, &raw),
		chromedp.Evaluate(`location.href`, &finalURL),
	)
	if err != nil {
		return nil, "", fmt.Errorf("browser run: %w", err)
	}

	var probe struct {
		Error string `json:"error"`
	}
	if json.Unmarshal([]byte(raw), &probe) == nil && probe.Error != "" {
		return nil, "", fmt.Errorf("extractor: %s", probe.Error)
	}
	var filters []Filter
	if err := json.Unmarshal([]byte(raw), &filters); err != nil {
		return nil, "", fmt.Errorf("parse extractor output: %w (raw: %.200s)", err, raw)
	}

	if !c.full {
		return filters, finalURL, nil
	}

	// Fully scroll every multiselect (Производитель, Модель, Процессор, Линейка процессора,
	// Видеокарта, Разрешение экрана, Объем видеопамяти, ОС, …) to harvest the complete,
	// correctly-labelled option list. Each is an independent flat catalogue.
	for i := range filters {
		f := &filters[i]
		if f.Type != "multiselect" {
			continue
		}
		optsFull, err := fullyScroll(ctx, f.ParamID)
		if err != nil {
			fmt.Fprintf(os.Stderr, "warning: %s (%s): %v\n", f.Label, f.ParamID, err)
			continue
		}
		if len(optsFull) > 0 {
			f.Options = optsFull
		}
		fmt.Fprintf(os.Stderr, "%s (%s): %d options\n", f.Label, f.ParamID, len(f.Options))
	}
	return filters, finalURL, nil
}

// clickSidebarCategory clicks the rubricator (left-sidebar) subcategory link whose
// text matches `name`, then waits for the filter panel to re-render for the new
// category. Avito builds these links dynamically each visit, so we locate the link by
// its visible text. A no-op when name is empty or absent.
func clickSidebarCategory(name string) chromedp.Action {
	if name == "" {
		return chromedp.ActionFunc(func(ctx context.Context) error { return nil })
	}
	js := `(function(){
		var want=` + jsString(name) + `.toLowerCase().trim();
		var links=Array.from(document.querySelectorAll('[data-marker^="category["][data-marker$="/clickable"]'));
		var a=links.find(function(e){return (e.textContent||"").toLowerCase().trim()===want;})
			|| links.find(function(e){return (e.textContent||"").toLowerCase().indexOf(want)>=0;});
		if(!a) return "MISS:"+links.map(function(e){return (e.textContent||"").trim();}).join("|");
		a.click();
		return "OK:"+(a.getAttribute("href")||"");
	})()`
	return chromedp.ActionFunc(func(ctx context.Context) error {
		var r string
		if err := chromedp.Evaluate(js, &r).Do(ctx); err != nil {
			return err
		}
		if len(r) >= 5 && r[:5] == "MISS:" {
			return fmt.Errorf("sidebar category %q not found; available: %s", name, r[5:])
		}
		fmt.Fprintln(os.Stderr, "clicked sidebar category:", name)
		return chromedp.Run(ctx,
			chromedp.Sleep(3*time.Second),
			chromedp.WaitVisible(`[data-marker="search-filters"]`, chromedp.ByQuery),
			chromedp.Sleep(6*time.Second),
		)
	})
}

func jsString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// --- Multiselect scrolling ----------------------------------------------------

var placeholderRe = regexp.MustCompile(`^\d+$`)

// isPlaceholder reports whether a label is an unrendered skeleton row. Avito draws
// virtualized rows with a bare numeric placeholder (e.g. "0170754") until the real
// text loads; laptop model/CPU/brand names are never bare numbers, so this is safe.
func isPlaceholder(label string) bool {
	l := strings.TrimSpace(label)
	return l == "" || placeholderRe.MatchString(l)
}

func batchHasPlaceholder(batch []Option) bool {
	for _, o := range batch {
		if o.Value != "" && isPlaceholder(o.Label) {
			return true
		}
	}
	return false
}

// fullyScroll opens a multiselect panel and scrolls its virtualized list to the very
// bottom, accumulating every option with its real (non-skeleton) label. At each scroll
// position it briefly waits for the visible rows to finish loading before recording them.
func fullyScroll(ctx context.Context, id string) ([]Option, error) {
	if err := ensureOpen(ctx, id); err != nil {
		return nil, err
	}
	_ = chromedp.Run(ctx, chromedp.Sleep(800*time.Millisecond))

	seen := map[string]bool{}
	var out []Option
	lastTop, stagnant := -1, 0
	for i := 0; i < 4000; i++ { // hard cap so a runaway list can't loop forever
		// Wait (a few short tries) for the rows at this scroll position to resolve from
		// skeletons to real labels before harvesting them.
		var batch []Option
		for w := 0; w < 4; w++ {
			batch = nil
			if err := chromedp.Run(ctx, chromedp.Evaluate(jsDumpOptions(id), &batch)); err != nil {
				return out, err
			}
			if !batchHasPlaceholder(batch) {
				break
			}
			_ = chromedp.Run(ctx, chromedp.Sleep(180*time.Millisecond))
		}
		for _, o := range batch {
			if o.Value == "" || isPlaceholder(o.Label) || seen[o.Value] {
				continue
			}
			seen[o.Value] = true
			out = append(out, o)
		}

		var top int
		if err := chromedp.Run(ctx, chromedp.Evaluate(jsScrollStep(id), &top)); err != nil {
			break
		}
		if top == lastTop { // reached the bottom — give it one more pass, then stop
			stagnant++
			if stagnant >= 2 {
				break
			}
		} else {
			stagnant = 0
		}
		lastTop = top
		_ = chromedp.Run(ctx, chromedp.Sleep(120*time.Millisecond))
	}
	_ = chromedp.Run(ctx, chromedp.Evaluate(jsClosePanel(id), nil), chromedp.Sleep(250*time.Millisecond))
	return out, nil
}

// ensureOpen opens a multiselect's option panel. A synthetic click usually works, but a
// freshly-loaded page sometimes needs a real mouse click, so we verify and retry.
func ensureOpen(ctx context.Context, id string) error {
	var r string
	if err := chromedp.Run(ctx, chromedp.Evaluate(jsOpenPanel(id), &r)); err != nil {
		return err
	}
	if r == "no-input" {
		return fmt.Errorf("multiselect params[%s] input not found", id)
	}
	_ = chromedp.Run(ctx, chromedp.Sleep(500*time.Millisecond))
	var open bool
	_ = chromedp.Run(ctx, chromedp.Evaluate(`!!document.querySelector('[data-marker="params[`+id+`]/list"]')`, &open))
	if !open {
		sel := `[data-marker="params[` + id + `]/multiselect-outline-input"]`
		clickCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		_ = chromedp.Run(clickCtx, chromedp.Click(sel, chromedp.ByQuery), chromedp.Sleep(1200*time.Millisecond))
		cancel()
	}
	return nil
}

// --- JS snippets driving the multiselects (parameterised by param id) ---------

func jsOpenPanel(id string) string {
	return `(function(){
		if(document.querySelector('[data-marker="params[` + id + `]/list"]')) return "open";
		var inp=document.querySelector('[data-marker="params[` + id + `]/multiselect-outline-input"]');
		if(!inp) return "no-input"; inp.click(); return "opened";
	})()`
}

func jsClosePanel(id string) string {
	return `(function(){
		if(!document.querySelector('[data-marker="params[` + id + `]/list"]')) return "closed";
		var inp=document.querySelector('[data-marker="params[` + id + `]/multiselect-outline-input"]');
		if(inp) inp.click(); return "closed";
	})()`
}

// jsDumpOptions returns [{value,label}] for the multiselect checkboxes currently rendered.
func jsDumpOptions(id string) string {
	return `(function(){
		var res=[];
		document.querySelectorAll('[data-marker^="params[` + id + `]/multiselect-button-checkbox("]').forEach(function(el){
			var m=el.getAttribute('data-marker');
			if(/\/toggle$/.test(m)) return;
			var v=m.match(/multiselect-button-checkbox\(([^)]+)\)/);
			if(v) res.push({value:v[1],label:(el.textContent||"").trim()});
		});
		return res;
	})()`
}

// jsScrollStep scrolls the virtualized list down by ~one viewport and returns the new
// scrollTop, so the caller can detect when the bottom is reached (value stops changing).
// The step is ~0.8 of a viewport so consecutive positions overlap and no rows are skipped.
func jsScrollStep(id string) string {
	return `(function(){
		var list=document.querySelector('[data-marker="params[` + id + `]/list"]');
		if(!list) return -1;
		var sc=list.querySelector('[class*="viewPortElement"]')
			|| list.querySelector('[data-marker="virtualized-list"]')
			|| list.querySelector('[class*="scroll"]') || list;
		sc.scrollTop=Math.min(sc.scrollTop+Math.max(sc.clientHeight*0.8,200), sc.scrollHeight);
		return Math.round(sc.scrollTop);
	})()`
}

// openMultiselects clicks each multiselect field with a real mouse event so its option
// panel renders once on the first page. A synthetic el.click() doesn't open them.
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

// expandAll runs the expander script up to `rounds` times, stopping early once a round
// clicks nothing new. Each round gives freshly-revealed controls a moment to render.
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
