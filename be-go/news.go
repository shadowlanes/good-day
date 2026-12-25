package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
)

type Source struct {
	Name string `json:"name"`
}

// Article is a stored headline. Impact and Reach are the model's ratings; they are kept so
// that a day can be recalibrated without asking the model again.
type Article struct {
	Title       string `json:"title"`
	URL         string `json:"url"`
	Description string `json:"description"`
	Source      Source `json:"source"`
	PublishedAt jsTime `json:"publishedAt"`
	Impact      int    `json:"impact"`
	Reach       int    `json:"reach"`
	rank        int    // place in its feed, 0 for the lead story
}

func (t *jsTime) UnmarshalJSON(b []byte) error { return t.Time.UnmarshalJSON(b) }

type feed struct{ name, url string }

var worldFeeds = []feed{
	{"BBC News", "https://feeds.bbci.co.uk/news/world/rss.xml"},
	{"Al Jazeera", "https://www.aljazeera.com/xml/rss/all.xml"},
	{"DW", "https://rss.dw.com/rdf/rss-en-world"},
	{"France 24", "https://www.france24.com/en/rss"},
	{"UN News", "https://news.un.org/feed/subscribe/en/news/all/rss.xml"},
	{"The Straits Times", "https://www.straitstimes.com/news/world/rss.xml"},
	{"The Hindu", "https://www.thehindu.com/news/international/feeder/default.rss"},
	{"Africanews", "https://www.africanews.com/feed/rss"},
}

// fetchFeeds reads every feed. A feed that fails is logged and skipped.
func fetchFeeds(ctx context.Context, feeds []feed) []Article {
	results := make([][]Article, len(feeds))
	var wg sync.WaitGroup
	for i, f := range feeds {
		wg.Go(func() {
			body, err := getBody(ctx, f.url, nil)
			if err == nil {
				results[i], err = parseFeed(body, f.name)
			}
			if err != nil {
				slog.Warn("Feed failed", "feed", f.name, "err", err)
			}
		})
	}
	wg.Wait()
	var all []Article
	for _, r := range results {
		all = append(all, r...)
	}
	return all
}

// parseFeed reads the items of an RSS 2.0 or RSS 1.0 (RDF) feed. Items without a title,
// link or date are skipped.
func parseFeed(body []byte, source string) ([]Article, error) {
	var articles []Article
	dec := xml.NewDecoder(bytes.NewReader(body))
	dec.Strict = false
	for {
		token, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return articles, nil
		}
		if err != nil {
			return articles, err
		}
		start, ok := token.(xml.StartElement)
		if !ok || start.Name.Local != "item" {
			continue
		}
		var item struct {
			Title       string `xml:"title"`
			Link        string `xml:"link"`
			Description string `xml:"description"`
			PubDate     string `xml:"pubDate"`
			Date        string `xml:"date"`
		}
		if err := dec.DecodeElement(&item, &start); err != nil {
			return articles, err
		}
		published, ok := parseFeedDate(item.PubDate + item.Date)
		title, link := plainText(item.Title), strings.TrimSpace(item.Link)
		if !ok || title == "" || !(strings.HasPrefix(link, "https://") || strings.HasPrefix(link, "http://")) {
			continue
		}
		articles = append(articles, Article{
			Title: title, URL: link, Description: truncate(plainText(item.Description), 200),
			Source: Source{source}, PublishedAt: jsTime{published}, rank: len(articles),
		})
	}
}

func parseFeedDate(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	// Go reads an unknown zone abbreviation as UTC, so name the one the feeds use.
	s = strings.Replace(strings.Replace(s, " EST", " -0500", 1), " EDT", " -0400", 1)
	for _, layout := range []string{time.RFC1123Z, "Mon, 2 Jan 2006 15:04:05 -0700", time.RFC1123, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

var tagRE = regexp.MustCompile(`<[^>]*>`)

func plainText(s string) string {
	return strings.Join(strings.Fields(html.UnescapeString(tagRE.ReplaceAllString(s, " "))), " ")
}

func truncate(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return strings.TrimSpace(string(r[:n])) + "…"
	}
	return s
}

const maxCandidates = 20

// shortlist picks the stories to send to the model: the given events, then the feed stories
// they do not cover, starting with those that the most feeds carry.
func shortlist(events, articles []Article) []Article {
	type story struct {
		best    Article
		words   map[string]bool
		sources map[string]bool
	}
	covered := func(words map[string]bool) bool {
		return slices.ContainsFunc(events, func(e Article) bool { return sameStory(titleWords(e.Title), words) })
	}
	byRank := slices.Clone(articles)
	slices.SortStableFunc(byRank, func(a, b Article) int { return a.rank - b.rank })
	var stories []*story
	for _, a := range byRank {
		words := titleWords(a.Title)
		if covered(words) {
			continue
		}
		i := slices.IndexFunc(stories, func(s *story) bool { return sameStory(s.words, words) })
		if i < 0 {
			stories = append(stories, &story{a, words, map[string]bool{a.Source.Name: true}})
		} else {
			stories[i].sources[a.Source.Name] = true
		}
	}
	slices.SortStableFunc(stories, func(a, b *story) int { return len(b.sources) - len(a.sources) })
	picked := slices.Clone(events)
	for _, s := range stories {
		if len(picked) >= maxCandidates {
			break
		}
		picked = append(picked, s.best)
	}
	return picked
}

var wordRE = regexp.MustCompile(`[\p{L}\p{N}]+`)

// titleWords returns the numbers and longer words of a title, cut short so that "killed"
// matches "kill".
func titleWords(title string) map[string]bool {
	words := map[string]bool{}
	for _, w := range wordRE.FindAllString(strings.ToLower(title), -1) {
		if r := []rune(w); len(r) >= 4 || (len(r) >= 2 && unicode.IsDigit(r[0])) {
			words[string(r[:min(len(r), 4)])] = true
		}
	}
	return words
}

// sameStory reports whether two titles share at least three words and half of the shorter title.
func sameStory(a, b map[string]bool) bool {
	shared := 0
	for w := range a {
		if b[w] {
			shared++
		}
	}
	return shared >= 3 && 2*shared >= min(len(a), len(b))
}

const wikipediaURL = "https://en.wikipedia.org/w/api.php"

func wikipediaTitle(day time.Time) string {
	return "Portal:Current events/" + day.Format("2006 January 2")
}

// fetchWikipedia returns the sourced events of Wikipedia's Current Events pages, which are
// the news for past days. The API accepts up to 50 days.
func fetchWikipedia(ctx context.Context, base string, days []time.Time) (map[time.Time][]Article, error) {
	titles := make([]string, len(days))
	byTitle := map[string]time.Time{}
	for i, day := range days {
		titles[i] = wikipediaTitle(day)
		byTitle[titles[i]] = day
	}
	params := url.Values{
		"action": {"query"}, "prop": {"revisions"}, "rvprop": {"content"}, "rvslots": {"main"},
		"format": {"json"}, "formatversion": {"2"}, "maxlag": {"5"}, "titles": {strings.Join(titles, "|")},
	}
	events := map[time.Time][]Article{}
	for {
		body, err := getBody(ctx, base, params)
		if err != nil {
			return nil, fmt.Errorf("Wikipedia: %w", err)
		}
		var data struct {
			Error    struct{ Info string }
			Continue map[string]string
			Query    struct {
				Pages []struct {
					Title     string
					Revisions []struct {
						Slots struct{ Main struct{ Content string } }
					}
				}
			}
		}
		if err := json.Unmarshal(body, &data); err != nil {
			return nil, fmt.Errorf("invalid Wikipedia response: %w", err)
		}
		if data.Error.Info != "" {
			return nil, fmt.Errorf("Wikipedia: %s", data.Error.Info)
		}
		for _, page := range data.Query.Pages {
			if day, ok := byTitle[page.Title]; ok && len(page.Revisions) > 0 {
				events[day] = parseCurrentEvents(page.Revisions[0].Slots.Main.Content, day)
			}
		}
		if len(data.Continue) == 0 {
			return events, nil
		}
		for k, v := range data.Continue {
			params.Set(k, v)
		}
	}
}

var (
	bulletRE    = regexp.MustCompile(`^(\*+)\s*(.*)$`)
	commentRE   = regexp.MustCompile(`(?s)<!--.*?-->|<ref[^>]*/>|<ref.*?</ref>`)
	extLinkRE   = regexp.MustCompile(`\[(https?://[^\s\]]+)\s*([^\]]*)\]`)
	wikiLinkRE  = regexp.MustCompile(`\[\[(?:[^\]|]*\|)?([^\]|]*)\]\]`)
	shipRE      = regexp.MustCompile(`\{\{(USS|USNS|USCGC|HMS|HMAS|INS|MV|MT|SS)\|([^|}]*)[^}]*\}\}`)
	convertRE   = regexp.MustCompile(`\{\{(?:convert|cvt)\|([^|}]*)\|([^|}]*)[^}]*\}\}`)
	keepTextRE  = regexp.MustCompile(`\{\{(?:nowrap|lang\|[^|}]*|translit\|[^|}]*|ill)\|([^|}]*)[^}]*\}\}`)
	templateRE  = regexp.MustCompile(`\{\{[^{}]*\}\}`)
	emptyParens = regexp.MustCompile(`\s*\(\s*\)`)
)

// parseCurrentEvents returns the bullets that cite a source. The bullets above one name its
// wider story ("Gaza war"), which becomes the description.
func parseCurrentEvents(wikitext string, day time.Time) []Article {
	var articles []Article
	var topics []string
	for _, line := range strings.Split(commentRE.ReplaceAllString(wikitext, ""), "\n") {
		m := bulletRE.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			topics = nil // a section heading
			continue
		}
		level := len(m[1])
		if len(topics) >= level {
			topics = topics[:level-1]
		}
		link := extLinkRE.FindStringSubmatch(m[2])
		text := wikiText(extLinkRE.ReplaceAllString(m[2], ""))
		if link == nil {
			topics = append(topics, text)
			continue
		}
		if text == "" {
			continue
		}
		articles = append(articles, Article{
			Title: text, URL: link[1], Description: strings.Join(topics, " / "),
			Source: Source{strings.Trim(wikiText(link[2]), "() ")}, PublishedAt: jsTime{day},
		})
	}
	return articles
}

func wikiText(s string) string {
	s = shipRE.ReplaceAllString(s, "$1 $2")
	s = convertRE.ReplaceAllString(s, "$1 $2")
	s = keepTextRE.ReplaceAllString(s, "$1")
	s = templateRE.ReplaceAllString(s, "")
	s = wikiLinkRE.ReplaceAllString(s, "$1")
	s = strings.NewReplacer("'''", "", "''", "").Replace(s)
	return emptyParens.ReplaceAllString(plainText(s), "")
}
