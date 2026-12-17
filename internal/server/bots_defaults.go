package server

import (
	"embed"
	"encoding/json"
	"regexp"
	"strings"
)

//go:embed *.json
var embeddedBotFiles embed.FS

var defaultBotTags = map[string]struct{}{
	"search-engine":  {},
	"social-preview": {},
	"ai-crawler":     {},
	"seo":            {},
}

type crawlerEntry struct {
	Pattern string   `json:"pattern"`
	Tags    []string `json:"tags"`
}

// defaultBotRegex is compiled at startup from crawler-user-agents.json when fetched at build time.
// If the file was not fetched (e.g. direct `go test`), it remains nil and defaultBotUserAgents is used.
var defaultBotRegex = initDefaultBotRegex()

func initDefaultBotRegex() *regexp.Regexp {
	data, err := embeddedBotFiles.ReadFile("crawler-user-agents.json")
	if err != nil {
		return nil
	}
	return loadCrawlerRegexFromJSON(data)
}

// loadCrawlerRegexFromJSON parses a monperrus/crawler-user-agents JSON payload, filters entries
// to search/social/AI/SEO crawlers, and compiles RE2-compatible patterns into one regex.
func loadCrawlerRegexFromJSON(data []byte) *regexp.Regexp {
	var entries []crawlerEntry
	if err := json.Unmarshal(data, &entries); err != nil || len(entries) == 0 {
		return nil
	}

	var valid []string
	for _, entry := range entries {
		if entry.Pattern == "" || !hasAllowedBotTag(entry.Tags) {
			continue
		}
		if _, err := regexp.Compile("(?i)" + entry.Pattern); err != nil {
			continue
		}
		valid = append(valid, entry.Pattern)
	}
	if len(valid) == 0 {
		return nil
	}

	combined, err := regexp.Compile("(?i)(?:" + strings.Join(valid, ")|(?:") + ")")
	if err != nil {
		return nil
	}
	return combined
}

func hasAllowedBotTag(tags []string) bool {
	for _, t := range tags {
		if _, ok := defaultBotTags[t]; ok {
			return true
		}
	}
	return false
}

// defaultBotUserAgents is the built-in list of lowercase User-Agent substrings
// identifying common search engine crawlers, social/link unfurlers, and AI bots.
var defaultBotUserAgents = []string{
	// Search engines
	"googlebot",
	"google-inspectiontool",
	"bingbot",
	"slurp",
	"duckduckbot",
	"baiduspider",
	"yandexbot",
	"sogou",
	"exabot",
	"applebot",
	"petalbot",
	"semrushbot",
	"ahrefsbot",
	// Social and link preview unfurlers
	"facebookexternalhit",
	"facebot",
	"twitterbot",
	"linkedinbot",
	"slackbot",
	"discordbot",
	"whatsapp",
	"telegrambot",
	"pinterestbot",
	"redditbot",
	"embedly",
	"quora link preview",
	"vkshare",
	"w3c_validator",
	"skypeuripreview",
	"bluesky",
	"mastodon",
	// AI crawlers
	"gptbot",
	"oai-searchbot",
	"chatgpt-user",
	"claudebot",
	"anthropic-ai",
	"perplexitybot",
	"bytespider",
	"ccbot",
	// Audits
	"lighthouse",
}
