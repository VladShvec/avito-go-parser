// Package createform parses the Avito "подать объявление" form.
//
// It authenticates with cookies (Avito blocks /additem without login), walks the
// category wizard (default Транспорт → Автомобили → Новый), and dumps every form
// field — label, form name, type, options — as JSON.
//
// Cookies: paste your logged-in avito.ru cookie header into cookies.txt (see README).
package createform

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

//go:embed extract.js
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

// Parse extracts every field from the add-item form selected by categoryPath.
// categoryPath is a '>'-separated wizard path.
func Parse(ctx context.Context, cookiesFile, categoryPath string, headless bool) (Result, error) {
	raw, actualCookiesFile, err := readCookiesFile(cookiesFile)
	if err != nil {
		return Result{}, fmt.Errorf("read cookies file %q: %w", cookiesFile, err)
	}
	if actualCookiesFile != cookiesFile {
		fmt.Fprintf(os.Stderr, "using cookies file %q\n", actualCookiesFile)
	}
	steps := strings.Split(categoryPath, ">")
	for i := range steps {
		steps[i] = strings.TrimSpace(steps[i])
		if steps[i] == "" {
			return Result{}, fmt.Errorf("category path contains an empty step")
		}
	}
	vacancy := strings.Contains(strings.ToLower(categoryPath), "вакансии")
	fields, err := scrape(ctx, string(raw), steps, headless, vacancy)
	if err != nil {
		return Result{}, err
	}
	return Result{
		URL:          "https://www.avito.ru/additem",
		CategoryPath: steps,
		ExtractedAt:  time.Now(),
		Count:        len(fields),
		Fields:       fields,
	}, nil
}

func scrape(ctx context.Context, cookieData string, steps []string, headless, vacancy bool) ([]Field, error) {
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.Flag("headless", headless),
		chromedp.Flag("disable-blink-features", "AutomationControlled"),
		chromedp.Flag("lang", "ru-RU"),
		chromedp.UserAgent("Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/149.0.0.0 Safari/537.36"),
		chromedp.WindowSize(1440, 900),
	)
	allocCtx, cancel := chromedp.NewExecAllocator(ctx, opts...)
	defer cancel()
	ctx, cancel = chromedp.NewContext(allocCtx)
	defer cancel()

	actions := []chromedp.Action{
		network.Enable(),
		setCookies(cookieData),
		chromedp.ActionFunc(func(ctx context.Context) error {
			_, _, _, _, err := page.Navigate("https://www.avito.ru/additem").Do(ctx)
			return err
		}),
		waitCategoryWizard(2 * time.Minute),
	}
	for _, label := range steps {
		actions = append(actions, clickWizard(label), chromedp.Sleep(4*time.Second))
	}
	// let the form settle after the last category pick
	actions = append(actions, chromedp.Sleep(4*time.Second))

	if err := chromedp.Run(ctx, actions...); err != nil {
		return nil, fmt.Errorf("browser run: %w", err)
	}

	var professions []Option
	if vacancy {
		var err error
		professions, err = collectProfessions(ctx)
		if err != nil {
			return nil, fmt.Errorf("collect professions: %w", err)
		}
	}

	var rawJSON string
	if err := chromedp.Run(ctx, chromedp.Evaluate(extractJS, &rawJSON)); err != nil {
		return nil, fmt.Errorf("extract fields: %w", err)
	}

	var fields []Field
	if err := json.Unmarshal([]byte(rawJSON), &fields); err != nil {
		return nil, fmt.Errorf("parse extractor output: %w (raw: %.200s)", err, rawJSON)
	}
	if len(fields) == 0 {
		return nil, fmt.Errorf("no fields found — check that cookies are valid (logged in) and the category path is correct")
	}
	if vacancy {
		fields = mergeProfessionField(fields, professions)
	}
	return fields, nil
}

func waitCategoryWizard(timeout time.Duration) chromedp.Action {
	return chromedp.ActionFunc(func(ctx context.Context) error {
		waitCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			var ready bool
			if err := chromedp.Evaluate(`document.querySelectorAll('[data-marker="category-wizard/button"]').length > 0`, &ready).Do(waitCtx); err != nil {
				return fmt.Errorf("check category wizard: %w", err)
			}
			if ready {
				return nil
			}
			select {
			case <-waitCtx.Done():
				return fmt.Errorf("category wizard did not appear within %s; complete Avito's IP check in the browser", timeout)
			case <-ticker.C:
			}
		}
	})
}

func readCookiesFile(path string) ([]byte, string, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		return data, path, nil
	}
	if !os.IsNotExist(err) {
		return nil, "", err
	}
	entries, readErr := os.ReadDir(filepath.Dir(path))
	if readErr != nil {
		return nil, "", err
	}
	want := filepath.Base(path)
	for _, entry := range entries {
		if entry.IsDir() || strings.TrimSpace(entry.Name()) != want {
			continue
		}
		actual := filepath.Join(filepath.Dir(path), entry.Name())
		data, readErr = os.ReadFile(actual)
		return data, actual, readErr
	}
	return nil, "", err
}

func collectProfessions(ctx context.Context) ([]Option, error) {
	openJS := `(function(){
		var fields=Array.from(document.querySelectorAll('[data-marker="field"]'));
		var field=fields.find(function(f){
			var node=f;
			for(var i=0;i<4&&node;i++,node=node.parentElement){
				if(/профессия/i.test(node.textContent||''))return true;
			}
			return false;
		});
		if(!field)return false;
		var control=field.querySelector('input:not([type="hidden"]),button,[role="combobox"],[role="button"]');
		if(!control)return false;
		control.click();
		return true;
	})()`
	var opened bool
	if err := chromedp.Run(ctx, chromedp.Evaluate(openJS, &opened), chromedp.Sleep(time.Second)); err != nil {
		return nil, err
	}
	if !opened {
		return nil, fmt.Errorf("profession field not found")
	}

	seen := make(map[string]struct{})
	options := make([]Option, 0)
	for step := 0; step < 500; step++ {
		var state struct {
			Found   bool     `json:"found"`
			AtEnd   bool     `json:"at_end"`
			Options []Option `json:"options"`
		}
		if err := chromedp.Run(ctx, chromedp.Evaluate(professionScrollJS, &state)); err != nil {
			return options, err
		}
		if !state.Found {
			return options, fmt.Errorf("profession dropdown not found")
		}
		for _, option := range state.Options {
			if option.Value == "" {
				continue
			}
			if _, ok := seen[option.Value]; ok {
				continue
			}
			seen[option.Value] = struct{}{}
			options = append(options, option)
		}
		if state.AtEnd {
			if len(options) == 0 {
				return nil, fmt.Errorf("profession dropdown has no options")
			}
			return options, nil
		}
		if err := chromedp.Run(ctx, chromedp.Sleep(250*time.Millisecond)); err != nil {
			return options, err
		}
	}
	return options, fmt.Errorf("profession dropdown did not reach the end after 500 scroll steps")
}

const professionScrollJS = `(function(){
	var wrappers=Array.from(document.querySelectorAll('[class*="multi-select-search-checkboxWrapper-"]'))
		.filter(function(el){return el.offsetParent!==null;});
	if(!wrappers.length)return {found:false,at_end:false,options:[]};
	var options=[];
	wrappers.forEach(function(wrapper){
		var control=wrapper.querySelector('input,[data-marker*="checkbox"],[data-value]')||wrapper;
		var marker=control.getAttribute('data-marker')||'';
		var match=marker.match(/multiselect-button-checkbox\(([^)]+)\)/)||marker.match(/\/checkbox\/([^/]+)$/);
		var value=match?match[1]:(control.getAttribute('value')||control.getAttribute('data-value')||'');
		var label=(wrapper.textContent||'').replace(/\s+/g,' ').trim();
		if(value&&value!=='all'&&value!=='toggle'&&label)options.push({value:value,label:label});
	});
	var scroll=wrappers[0].closest('[class*="expand-list-root-"]');
	scroll=scroll&&scroll.querySelector('[class*="expand-list-scroll-"]')||document.querySelector('[class*="expand-list-scroll-"]');
	if(!scroll)return {found:true,at_end:true,options:options};
	var atEnd=scroll.scrollTop+scroll.clientHeight>=scroll.scrollHeight-2;
	if(!atEnd){
		scroll.scrollTop=Math.min(scroll.scrollTop+Math.max(scroll.clientHeight*.65,80),scroll.scrollHeight-scroll.clientHeight);
		scroll.dispatchEvent(new Event('scroll',{bubbles:true}));
	}
	return {found:true,at_end:atEnd,options:options};
})()`

func mergeProfessionField(fields []Field, options []Option) []Field {
	for i := range fields {
		if !strings.EqualFold(strings.TrimSpace(fields[i].Label), "Профессия") {
			continue
		}
		fields[i].Type = "multiselect"
		fields[i].Options = options
		return fields
	}
	return append(fields, Field{Label: "Профессия", Type: "multiselect", Options: options})
}

// setCookies installs each "name=value" pair from a raw cookie header for the exact
// HTTPS origin. URL binding is important for Avito's secure authentication cookies.
func setCookies(header string) chromedp.Action {
	return chromedp.ActionFunc(func(ctx context.Context) error {
		var exported []struct {
			Name     string `json:"name"`
			Value    string `json:"value"`
			Domain   string `json:"domain"`
			Path     string `json:"path"`
			HTTPOnly bool   `json:"httpOnly"`
			Secure   bool   `json:"secure"`
		}
		if err := json.Unmarshal([]byte(header), &exported); err == nil && len(exported) > 0 {
			installed := 0
			for _, cookie := range exported {
				param := network.SetCookie(cookie.Name, cookie.Value).
					WithDomain(cookie.Domain).
					WithPath(cookie.Path).
					WithHTTPOnly(cookie.HTTPOnly).
					WithSecure(cookie.Secure)
				if err := param.Do(ctx); err != nil {
					fmt.Fprintf(os.Stderr, "warning: skipped JSON cookie %q: %v\n", cookie.Name, err)
					continue
				}
				installed++
			}
			if installed == 0 {
				return fmt.Errorf("none of %d JSON cookies could be installed", len(exported))
			}
			fmt.Fprintf(os.Stderr, "installed %d of %d JSON cookies\n", installed, len(exported))
			return nil
		}
		for _, pair := range strings.Split(strings.TrimSpace(header), ";") {
			pair = strings.TrimSpace(pair)
			eq := strings.Index(pair, "=")
			if eq <= 0 {
				continue
			}
			name := strings.TrimSpace(pair[:eq])
			val := pair[eq+1:]
			if err := network.SetCookie(name, val).
				WithURL("https://www.avito.ru/").
				WithPath("/").
				WithSecure(true).
				Do(ctx); err != nil {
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
		return 'MISS:'+JSON.stringify({
			url:location.href,
			title:document.title,
			buttons:bs.map(function(e){return (e.textContent||'').trim();}),
			page_text:(document.body&&document.body.innerText||'').replace(/\s+/g,' ').trim().slice(0,500)
		});
	})()`
	return chromedp.ActionFunc(func(ctx context.Context) error {
		var r string
		if err := chromedp.Evaluate(js, &r).Do(ctx); err != nil {
			return err
		}
		if strings.HasPrefix(r, "MISS:") {
			return fmt.Errorf("wizard step %q not found; page: %s", label, strings.TrimPrefix(r, "MISS:"))
		}
		return nil
	})
}

func jsString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
