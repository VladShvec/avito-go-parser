// Command electronics parses an Avito electronics category listing page and prints
// the available search filters as JSON. It is a focused variant of the top-level
// cars parser, defaulting to the Astrakhan phones category.
//
// Avito blocks plain HTTP clients ("Доступ ограничен: проблема с IP"), so a real
// (headful) Chrome is required. Usage:
//
//	go run ./cmd/electronics                                   # Astrakhan phones (default)
//	go run ./cmd/electronics -url https://www.avito.ru/moskva/telefony
//	go run ./cmd/electronics -o electronics_phones_filters.json
//	go run ./cmd/electronics -headless                          # try headless (blocked more often)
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

//go:embed extract.js
var extractJS string

//go:embed expand.js
var expandJS string

type Option struct {
	Value string `json:"value"`
	Label string `json:"label"`
	// Models is populated only for Производитель (brand) options: the per-brand model
	// list that Avito reveals when the brand is selected. Omitted for other filters.
	Models []Option `json:"models,omitempty"`
}

// brandParamID is the Avito param id of the Производитель (manufacturer) multiselect;
// modelParamID is the Модель (model) multiselect that appears once a brand is selected.
const (
	brandParamID = "110618"
	modelParamID = "110617"
)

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
	url := flag.String("url", "https://www.avito.ru/astrahan/telefony", "Avito electronics landing page URL")
	category := flag.String("category", "Мобильные телефоны", "left-sidebar subcategory to click (empty = stay on -url); its link is generated dynamically each visit")
	out := flag.String("o", "electronics_phones_filters.json", "write JSON to this file in addition to stdout")
	headless := flag.Bool("headless", false, "run Chrome headless (Avito blocks this more often)")
	wait := flag.Duration("wait", 12*time.Second, "how long to wait for filters to render")
	models := flag.Bool("models", true, "also collect per-brand models for the popular manufacturers (slower)")
	flag.Parse()

	filters, finalURL, err := scrape(*url, *category, *headless, *wait, *models)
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

func scrape(url, category string, headless bool, wait time.Duration, withModels bool) ([]Filter, string, error) {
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
	// Collecting per-brand models clicks through every popular manufacturer, so it needs
	// a much larger budget than a plain filter scrape.
	budget := wait + 90*time.Second
	if withModels {
		budget = wait + 12*time.Minute
	}
	ctx, cancel = context.WithTimeout(ctx, budget)
	defer cancel()

	var raw, finalURL string
	err := chromedp.Run(ctx,
		// Low-level navigate: Avito's `load` event may never fire, so don't wait for it.
		chromedp.ActionFunc(func(ctx context.Context) error {
			_, _, _, _, err := page.Navigate(url).Do(ctx)
			return err
		}),
		chromedp.WaitVisible(`[data-marker="search-filters"]`, chromedp.ByQuery),
		chromedp.Sleep(wait),
		// Click the left-sidebar subcategory (e.g. "Мобильные телефоны"). Its URL is
		// generated per-visit, so we click the link by its text rather than hardcode it.
		clickSidebarCategory(category),
		// Reveal hidden options: expand "Показать ещё" lists and open multiselects
		// (e.g. Производитель / Марка) so their choices render.
		expandAll(6),
		openMultiselects(),
		chromedp.Evaluate(extractJS, &raw),
		chromedp.Evaluate(`location.href`, &finalURL),
	)
	if err != nil {
		return nil, "", fmt.Errorf("browser run: %w", err)
	}

	// The extractor returns either a filter array or an {error:...} object.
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

	if withModels {
		models, err := collectModels(ctx)
		if err != nil {
			// Non-fatal: keep the filters we have, just warn that models are missing.
			fmt.Fprintln(os.Stderr, "warning: collecting models failed:", err)
		} else {
			attachModels(filters, models)
		}
	}
	return filters, finalURL, nil
}

// attachModels merges the per-brand model lists into the Производитель filter's options.
func attachModels(filters []Filter, models map[string][]Option) {
	for i := range filters {
		if filters[i].ParamID != brandParamID {
			continue
		}
		for j := range filters[i].Options {
			if m, ok := models[filters[i].Options[j].Value]; ok {
				filters[i].Options[j].Models = m
			}
		}
	}
}

// clickSidebarCategory clicks the rubricator (left-sidebar) subcategory link whose
// text matches `name` (e.g. "Мобильные телефоны"), then waits for the filter panel
// to re-render for the new category. Avito builds these links dynamically each visit,
// so we locate the link by its visible text. A no-op when name is empty or absent.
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
		// SPA navigation: wait for the new listing's filters to settle.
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

// collectModels drives the manufacturer multiselect: for each popular brand it selects
// the brand, waits for the Модель multiselect to appear, opens it, reads every model
// (scrolling the virtualized list), then deselects the brand and moves on. It returns
// a map of brand value -> its models. Individual brand failures are skipped, not fatal.
func collectModels(ctx context.Context) (map[string][]Option, error) {
	// Make sure the brand panel is open, then read the "Популярное" group.
	if err := chromedp.Run(ctx, chromedp.Evaluate(jsOpenBrandPanel, nil), chromedp.Sleep(2*time.Second)); err != nil {
		return nil, err
	}
	var brands []Option
	if err := chromedp.Run(ctx, chromedp.Evaluate(jsPopularBrands, &brands)); err != nil {
		return nil, err
	}
	if len(brands) == 0 {
		return nil, fmt.Errorf("no popular brands found (is the Производитель panel open?)")
	}
	fmt.Fprintf(os.Stderr, "collecting models for %d popular brands...\n", len(brands))

	out := make(map[string][]Option, len(brands))
	for _, b := range brands {
		models, err := modelsForBrand(ctx, b.Value)
		if err != nil {
			fmt.Fprintf(os.Stderr, "  %s: %v (skipped)\n", b.Label, err)
			continue
		}
		out[b.Value] = models
		fmt.Fprintf(os.Stderr, "  %s: %d models\n", b.Label, len(models))
	}
	// Leave the brand panel closed so the page is in a clean state.
	_ = chromedp.Run(ctx, chromedp.Evaluate(jsCloseBrandPanel, nil))
	return out, nil
}

// modelsForBrand selects one brand, harvests its models, then deselects it again.
func modelsForBrand(ctx context.Context, brandVal string) ([]Option, error) {
	// Select the brand and wait for the Модель multiselect to render.
	if err := chromedp.Run(ctx,
		chromedp.Evaluate(jsOpenBrandPanel, nil),
		chromedp.Sleep(time.Second),
		chromedp.Evaluate(jsSetBrand(brandVal, true), nil),
	); err != nil {
		return nil, err
	}
	if err := waitForModelInput(ctx, 12*time.Second); err != nil {
		// No model filter for this brand — deselect and report empty.
		_ = chromedp.Run(ctx, chromedp.Evaluate(jsOpenBrandPanel, nil), chromedp.Sleep(time.Second),
			chromedp.Evaluate(jsSetBrand(brandVal, false), nil))
		return nil, err
	}

	// Open the model panel and harvest options, scrolling until the list stops growing.
	if err := chromedp.Run(ctx, chromedp.Evaluate(jsOpenModelPanel, nil), chromedp.Sleep(2*time.Second)); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var models []Option
	lastTop := -1
	for i := 0; i < 300; i++ { // hard cap so a runaway list can't loop forever
		var batch []Option
		if err := chromedp.Run(ctx, chromedp.Evaluate(jsDumpModels, &batch)); err != nil {
			return nil, err
		}
		for _, m := range batch {
			if m.Value != "" && !seen[m.Value] {
				seen[m.Value] = true
				models = append(models, m)
			}
		}
		var top int
		if err := chromedp.Run(ctx, chromedp.Evaluate(jsScrollModelStep, &top)); err != nil {
			break
		}
		if top == lastTop { // reached the bottom — no further scrolling possible
			break
		}
		lastTop = top
		_ = chromedp.Run(ctx, chromedp.Sleep(300*time.Millisecond))
	}

	// Close the model panel, then reopen the brand panel and deselect the brand.
	_ = chromedp.Run(ctx,
		chromedp.Evaluate(jsCloseModelPanel, nil),
		chromedp.Sleep(700*time.Millisecond),
		chromedp.Evaluate(jsOpenBrandPanel, nil),
		chromedp.Sleep(time.Second),
		chromedp.Evaluate(jsSetBrand(brandVal, false), nil),
		chromedp.Sleep(time.Second),
	)
	return models, nil
}

// waitForModelInput polls until the Модель multiselect input exists (or times out).
func waitForModelInput(ctx context.Context, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		var present bool
		if err := chromedp.Run(ctx, chromedp.Evaluate(
			`!!document.querySelector('[data-marker="params[`+modelParamID+`]/multiselect-outline-input"]')`, &present)); err != nil {
			return err
		}
		if present {
			return nil
		}
		if err := chromedp.Run(ctx, chromedp.Sleep(500*time.Millisecond)); err != nil {
			return err
		}
	}
	return fmt.Errorf("model filter did not appear")
}

// --- JS snippets driving the brand/model multiselects -------------------------

const jsOpenBrandPanel = `(function(){
	if(document.querySelector('[data-marker="params[` + brandParamID + `]/list"]')) return "open";
	var inp=document.querySelector('[data-marker="params[` + brandParamID + `]/multiselect-outline-input"]');
	if(!inp) return "no-input"; inp.click(); return "opened";
})()`

const jsCloseBrandPanel = `(function(){
	if(!document.querySelector('[data-marker="params[` + brandParamID + `]/list"]')) return "closed";
	var inp=document.querySelector('[data-marker="params[` + brandParamID + `]/multiselect-outline-input"]');
	if(inp) inp.click(); return "closed";
})()`

// jsPopularBrands returns [{value,label}] for the brands under the "Популярное" group.
const jsPopularBrands = `(function(){
	var list=document.querySelector('[data-marker="params[` + brandParamID + `]/list"]');
	if(!list) return [];
	var res=[], cur="";
	list.querySelectorAll('[data-marker*="multiselect-group-header("],[data-marker^="params[` + brandParamID + `]/multiselect-button-checkbox("]').forEach(function(el){
		var m=el.getAttribute('data-marker');
		var gh=m.match(/multiselect-group-header\(([^)]+)\)/);
		if(gh){cur=gh[1];return;}
		if(/\/toggle$/.test(m)) return;
		if(cur!=="Популярное") return;
		var v=m.match(/multiselect-button-checkbox\(([^)]+)\)/);
		if(v) res.push({value:v[1],label:(el.textContent||"").trim()});
	});
	return res;
})()`

// jsSetBrand builds JS that toggles a brand checkbox to the desired checked state.
// The full data-marker (with the brand value) is baked in from Go, so no fragile
// string concatenation happens inside the page.
func jsSetBrand(brandVal string, want bool) string {
	marker := fmt.Sprintf(`params[%s]/multiselect-button-checkbox(%s)`, brandParamID, brandVal)
	return fmt.Sprintf(`(function(){
		var want=%t;
		var tog=document.querySelector('[data-marker="%s/toggle"]');
		var lab=document.querySelector('[data-marker^="%s"]');
		if(!lab) return "missing";
		var checked=tog?!!tog.checked:false;
		if(checked!==want){(lab.closest('label,[role="button"]')||lab).click();}
		return "ok";
	})()`, want, marker, marker)
}

const jsOpenModelPanel = `(function(){
	if(document.querySelector('[data-marker="params[` + modelParamID + `]/list"]')) return "open";
	var inp=document.querySelector('[data-marker="params[` + modelParamID + `]/multiselect-outline-input"]');
	if(!inp) return "no-input"; inp.click(); return "opened";
})()`

const jsCloseModelPanel = `(function(){
	var inp=document.querySelector('[data-marker="params[` + modelParamID + `]/multiselect-outline-input"]');
	if(inp) inp.click(); return "ok";
})()`

// jsDumpModels returns [{value,label}] for the model checkboxes currently rendered.
const jsDumpModels = `(function(){
	var res=[];
	document.querySelectorAll('[data-marker^="params[` + modelParamID + `]/multiselect-button-checkbox("]').forEach(function(el){
		var m=el.getAttribute('data-marker');
		if(/\/toggle$/.test(m)) return;
		var v=m.match(/multiselect-button-checkbox\(([^)]+)\)/);
		if(v) res.push({value:v[1],label:(el.textContent||"").trim()});
	});
	return res;
})()`

// jsScrollModelStep scrolls the virtualized model list down by ~one viewport and returns
// the new scrollTop, so the caller can detect when the bottom is reached (value stops
// changing). The scroll container is the virtualized list's viewport element; the visible
// rows are recycled as it scrolls, so the caller must accumulate rows across steps.
const jsScrollModelStep = `(function(){
	var list=document.querySelector('[data-marker="params[` + modelParamID + `]/list"]');
	if(!list) return -1;
	var sc=list.querySelector('[class*="viewPortElement"]')
		|| list.querySelector('[data-marker="virtualized-list"]')
		|| list.querySelector('[class*="scroll"]') || list;
	sc.scrollTop=Math.min(sc.scrollTop+Math.max(sc.clientHeight*0.85,120), sc.scrollHeight);
	return Math.round(sc.scrollTop);
})()`

// openMultiselects clicks each multiselect field (e.g. Производитель) with a real
// mouse event so its option panel renders. A synthetic el.click() doesn't open them.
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
