// Command vacancies parses an Avito vacancies category, including its filters and
// every vacancy visible across the paginated search result.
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

type pageData struct {
	Filters []Filter `json:"filters"`
}

type Result struct {
	URL         string    `json:"url"`
	ExtractedAt time.Time `json:"extracted_at"`
	Count       int       `json:"count"`
	Filters     []Filter  `json:"filters"`
}

type config struct {
	url      string
	out      string
	headless bool
	wait     time.Duration
	timeout  time.Duration
}

func main() {
	var c config
	flag.StringVar(&c.url, "url", "https://www.avito.ru/astrahan/vakansii", "Avito vacancies category URL")
	flag.StringVar(&c.out, "o", "vacancies.json", "output JSON file (empty disables file output)")
	flag.BoolVar(&c.headless, "headless", false, "run Chrome headless")
	flag.DurationVar(&c.wait, "wait", 5*time.Second, "time to let each result page settle")
	flag.DurationVar(&c.timeout, "timeout", 30*time.Minute, "overall scraping timeout (0 = unlimited)")
	flag.Parse()

	res, err := scrape(c)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	data, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		fmt.Fprintln(os.Stderr, "marshal:", err)
		os.Exit(1)
	}
	fmt.Println(string(data))
	if c.out != "" {
		if err := os.WriteFile(c.out, data, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, "write:", err)
			os.Exit(1)
		}
		fmt.Fprintln(os.Stderr, "wrote", c.out)
	}
}

func scrape(c config) (Result, error) {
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
	if c.timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, c.timeout)
		defer cancel()
	}

	data, err := scrapePage(ctx, c.url, c.wait)
	if err != nil {
		return Result{}, err
	}
	for i := range data.Filters {
		if data.Filters[i].Type != "multiselect" {
			continue
		}
		options, err := fullyScroll(ctx, data.Filters[i].ParamID)
		if err != nil {
			fmt.Fprintf(os.Stderr, "warning: %s (%s): %v\n", data.Filters[i].Label, data.Filters[i].ParamID, err)
			continue
		}
		data.Filters[i].Options = mergeOptions(data.Filters[i].Options, options)
		fmt.Fprintf(os.Stderr, "%s (%s): %d options\n", data.Filters[i].Label, data.Filters[i].ParamID, len(data.Filters[i].Options))
	}
	return Result{URL: c.url, ExtractedAt: time.Now(), Count: len(data.Filters), Filters: data.Filters}, nil
}

func mergeOptions(current, additional []Option) []Option {
	seen := make(map[string]struct{}, len(current)+len(additional))
	merged := make([]Option, 0, len(current)+len(additional))
	for _, option := range append(current, additional...) {
		if option.Value == "" {
			continue
		}
		if _, ok := seen[option.Value]; ok {
			continue
		}
		seen[option.Value] = struct{}{}
		merged = append(merged, option)
	}
	return merged
}

func scrapePage(ctx context.Context, pageURL string, wait time.Duration) (pageData, error) {
	var raw string
	err := chromedp.Run(ctx,
		chromedp.ActionFunc(func(ctx context.Context) error {
			_, _, _, _, err := page.Navigate(pageURL).Do(ctx)
			return err
		}),
		chromedp.WaitVisible(`[data-marker="catalog-serp"]`, chromedp.ByQuery),
		chromedp.Sleep(wait),
		expandAll(8),
		chromedp.Evaluate(extractJS, &raw),
	)
	if err != nil {
		return pageData{}, fmt.Errorf("browser run: %w", err)
	}
	var data pageData
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		return pageData{}, fmt.Errorf("parse extractor output: %w (raw: %.200s)", err, raw)
	}
	return data, nil
}

var placeholderRe = regexp.MustCompile(`^\d+$`)

func fullyScroll(ctx context.Context, id string) ([]Option, error) {
	if err := ensureOpen(ctx, id); err != nil {
		return nil, err
	}
	if err := chromedp.Run(ctx, expandAll(8)); err != nil {
		return nil, fmt.Errorf("expand menu: %w", err)
	}
	seen := make(map[string]struct{})
	options := make([]Option, 0)
	lastTop, stagnant := -1, 0
	for i := 0; i < 500; i++ {
		var batch []Option
		for attempt := 0; attempt < 5; attempt++ {
			if err := chromedp.Run(ctx, chromedp.Evaluate(jsDumpOptions(id), &batch)); err != nil {
				return options, err
			}
			if !hasPlaceholder(batch) {
				break
			}
			_ = chromedp.Run(ctx, chromedp.Sleep(200*time.Millisecond))
		}
		for _, option := range batch {
			if option.Value == "" || isPlaceholder(option.Label) {
				continue
			}
			if _, ok := seen[option.Value]; ok {
				continue
			}
			seen[option.Value] = struct{}{}
			options = append(options, option)
		}
		var top int
		if err := chromedp.Run(ctx, chromedp.Evaluate(jsScrollStep(id), &top)); err != nil {
			return options, err
		}
		if top == -2 {
			break
		}
		if top == lastTop {
			stagnant++
			if stagnant >= 2 {
				break
			}
		} else {
			stagnant = 0
		}
		lastTop = top
		_ = chromedp.Run(ctx, chromedp.Sleep(150*time.Millisecond))
	}
	_ = chromedp.Run(ctx, chromedp.Evaluate(jsClosePanel(id), nil))
	return options, nil
}

func ensureOpen(ctx context.Context, id string) error {
	var open bool
	if err := chromedp.Run(ctx, chromedp.Evaluate(jsMenuOpen(id), &open)); err != nil {
		return err
	}
	if open {
		return nil
	}
	selector := `[data-marker="params[` + id + `]/multiselect-outline-input"],` +
		`[data-marker="params[` + id + `]/multiselect-input"],` +
		`[data-marker^="params[` + id + `]/"][data-marker*="multiselect"][data-marker$="input"]`
	clickCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := chromedp.Run(clickCtx, chromedp.Click(selector, chromedp.ByQuery), chromedp.Sleep(time.Second)); err != nil {
		return fmt.Errorf("open menu: %w", err)
	}
	if err := chromedp.Run(ctx, chromedp.Evaluate(jsMenuOpen(id), &open)); err != nil {
		return err
	}
	if !open {
		return fmt.Errorf("menu did not open")
	}
	return nil
}

func isPlaceholder(label string) bool {
	label = strings.TrimSpace(label)
	return label == "" || placeholderRe.MatchString(label)
}

func hasPlaceholder(options []Option) bool {
	for _, option := range options {
		if option.Value != "" && isPlaceholder(option.Label) {
			return true
		}
	}
	return false
}

func jsDumpOptions(id string) string {
	return `(function(){
		var input=document.querySelector('[data-marker^="params[` + id + `]/"][data-marker*="multiselect"][data-marker$="input"]');
		var list=` + jsFindList(id) + `;
		if(!list)return [];
		var out=[],seen={};
		list.querySelectorAll('[data-marker],input[type="checkbox"],input[type="radio"]').forEach(function(el){
			var marker=el.getAttribute('data-marker')||'';
			var match=marker.match(/multiselect-button-checkbox\(([^)]+)\)/)||marker.match(/\/checkbox\/([^/]+)$/)||marker.match(/\/option\(([^)]+)\)$/);
			var value=match?match[1]:(el.matches('input')?el.value:'');
			if(!value||value==='all'||value==='toggle'||value==='on'||seen[value])return;
			var label=el.closest('label')||el;
			var text=(label.textContent||'').replace(/\s+/g,' ').trim();
			if(!text)return;
			seen[value]=1;
			out.push({value:value,label:text});
		});
		return out;
	})()`
}

func jsScrollStep(id string) string {
	return `(function(){
		var list=` + jsFindList(id) + `;
		if(!list)return -1;
		var scrollables=[list].concat(Array.from(list.querySelectorAll('*'))).filter(function(el){
			return el.clientHeight>0&&el.scrollHeight>el.clientHeight+2;
		});
		if(!scrollables.length)return -2;
		var moved=false,total=0;
		scrollables.forEach(function(sc){
			total+=Math.round(sc.scrollTop);
			if(sc.scrollTop+sc.clientHeight>=sc.scrollHeight-2)return;
			var before=sc.scrollTop;
			sc.scrollTop=Math.min(sc.scrollTop+Math.max(sc.clientHeight*.8,120),sc.scrollHeight-sc.clientHeight);
			if(sc.scrollTop>before)moved=true;
		});
		return moved?total+1:-2;
	})()`
}

func jsClosePanel(id string) string {
	return `(function(){var input=document.querySelector('[data-marker^="params[` + id + `]/"][data-marker*="multiselect"][data-marker$="input"]');if(input&&input.getAttribute('aria-expanded')==='true')input.click();})()`
}

func jsMenuOpen(id string) string {
	return `!!` + jsFindList(id)
}

func jsFindList(id string) string {
	return `(function(){
		var input=document.querySelector('[data-marker^="params[` + id + `]/"][data-marker*="multiselect"][data-marker$="input"]');
		var list=document.querySelector('[data-marker="params[` + id + `]/list"]')||(input&&input.getAttribute('aria-controls')&&document.getElementById(input.getAttribute('aria-controls')));
		if(list)return list;
		var option=document.querySelector('[data-marker^="params[` + id + `]/multiselect-button-checkbox("]');
		if(option)return option.closest('[role="listbox"],[role="dialog"]')||option.parentElement;
		if('` + id + `'!=='144170')return null;
		var headers=Array.from(document.querySelectorAll('[class*="header-xm"]'));
		var popular=headers.find(function(el){return (el.textContent||'').replace(/\s+/g,' ').trim().toLowerCase()==='популярные';});
		if(!popular)return null;
		var dialog=popular.closest('[role="dialog"]');
		if(dialog)return dialog;
		var node=popular.parentElement;
		while(node&&node!==document.body){
			var hasAll=Array.from(node.querySelectorAll('[class*="header-xm"]')).some(function(el){return (el.textContent||'').replace(/\s+/g,' ').trim().toLowerCase()==='все';});
			if(hasAll&&node.querySelectorAll('input[type="checkbox"],input[type="radio"]').length>10)return node;
			node=node.parentElement;
		}
		return popular.parentElement;
	})()`
}

func expandAll(rounds int) chromedp.Action {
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
