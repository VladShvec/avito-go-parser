// Command parser is the single entrypoint for Avito search filters and create forms.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"avito-parser/internal/categoryparser"
	"avito-parser/internal/createform"
)

type result struct {
	URL         string                  `json:"url"`
	ExtractedAt time.Time               `json:"extracted_at"`
	Count       int                     `json:"count"`
	Filters     []categoryparser.Filter `json:"filters"`
}

func main() {
	pageURL := flag.String("url", "", "Avito category/search URL")
	out := flag.String("o", "filters.json", "output JSON file")
	headless := flag.Bool("headless", false, "run Chrome headless")
	wait := flag.Duration("wait", 12*time.Second, "time to let category filters render")
	createForm := flag.Bool("create-form", false, "parse the add-item form instead of category filters")
	path := flag.String("path", "", "additem category path, for example Работа>Вакансии")
	cookies := flag.String("cookies", "", "cookies.txt or exported cookies.json for /additem")
	timeout := flag.Duration("timeout", 15*time.Minute, "overall command timeout")
	flag.Parse()

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	if *createForm {
		if err := runCreateForm(ctx, *path, *cookies, *out, *headless); err != nil {
			fatalf("create form: %v", err)
		}
		return
	}
	if *pageURL == "" {
		fatalf("-url is required when parsing filters")
	}
	parsed, err := url.Parse(*pageURL)
	if err != nil || parsed.Host == "" {
		fatalf("invalid URL %q", *pageURL)
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "avito.ru" && !strings.HasSuffix(host, ".avito.ru") {
		fatalf("unsupported host %q: expected avito.ru", parsed.Hostname())
	}
	if err := runCategory(ctx, *pageURL, *out, *headless, *wait); err != nil {
		fatalf("category filters: %v", err)
	}
}

func runCategory(ctx context.Context, pageURL, output string, headless bool, wait time.Duration) error {
	filters, err := categoryparser.ScrapeContext(ctx, pageURL, headless, wait)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(result{
		URL: pageURL, ExtractedAt: time.Now(), Count: len(filters), Filters: filters,
	}, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal: %w", err)
	}
	if err := os.WriteFile(output, data, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", output, err)
	}
	fmt.Println(string(data))
	fmt.Fprintln(os.Stderr, "wrote", output)
	return nil
}

func runCreateForm(ctx context.Context, path, cookies, output string, headless bool) error {
	if path == "" {
		return fmt.Errorf("-path is required for /additem")
	}
	if cookies == "" {
		cookies = "cookies.txt"
	}
	parsed, err := createform.Parse(ctx, cookies, path, headless)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(parsed, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal: %w", err)
	}
	if err := os.WriteFile(output, data, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", output, err)
	}
	fmt.Println(string(data))
	fmt.Fprintln(os.Stderr, "wrote", output)
	return nil
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "error: "+format+"\n", args...)
	os.Exit(1)
}
