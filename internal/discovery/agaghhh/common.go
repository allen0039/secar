package agaghhh

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"

	"mgb-light/internal/domain"
	"mgb-light/internal/fetch"
	"mgb-light/internal/match"
)

const userAgent = "mgbd/0.1 (+local M2)"

func validateHTMLResponse(response *fetch.Response, err error) (*goquery.Document, error) {
	if err != nil {
		return nil, err
	}
	if response == nil {
		return nil, &fetch.Error{Kind: fetch.ParseError, Message: "empty source response"}
	}
	if response.Kind != "" && response.Kind != fetch.OK {
		return nil, &fetch.Error{
			Kind: response.Kind, Status: response.Status,
			Message: "source page rejected",
		}
	}
	switch response.Status {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return nil, &fetch.Error{Kind: fetch.Unauthorized, Status: response.Status, Message: "login required"}
	case http.StatusForbidden:
		return nil, &fetch.Error{Kind: fetch.Forbidden, Status: response.Status, Message: "access forbidden"}
	case http.StatusTooManyRequests:
		return nil, &fetch.Error{Kind: fetch.RateLimited, Status: response.Status, Message: "rate limited"}
	default:
		return nil, &fetch.Error{Kind: fetch.ParseError, Status: response.Status, Message: "unexpected source status"}
	}
	if len(bytes.TrimSpace(response.Body)) == 0 {
		return nil, &fetch.Error{Kind: fetch.ParseError, Message: "empty source page"}
	}
	var finalURL *url.URL
	if strings.TrimSpace(response.FinalURL) != "" {
		finalURL, _ = url.Parse(response.FinalURL)
	}
	if reason := fetch.DetectChallenge(finalURL, response.Header, response.Body); reason != "" {
		return nil, &fetch.Error{Kind: fetch.Challenge, Status: response.Status, Message: reason}
	}
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(response.Body))
	if err != nil {
		return nil, &fetch.Error{Kind: fetch.ParseError, Message: "malformed source page"}
	}
	if isLoginEmptyState(doc) {
		return nil, &fetch.Error{Kind: fetch.Unauthorized, Status: response.Status, Message: "login required"}
	}
	return doc, nil
}

func isLoginEmptyState(doc *goquery.Document) bool {
	if doc == nil || doc.Find("input[type=password], input[type='password']").Length() > 0 {
		return false
	}
	main := doc.Find("main#main-content").First()
	if main.Length() == 0 {
		main = doc.Find("main").First()
	}
	if main.Length() == 0 {
		return false
	}
	text := cleanText(main.Text())
	return strings.Contains(text, "請先登入") || strings.Contains(text, "请先登入")
}

func resolveSameHostURL(baseRaw, raw string) (string, error) {
	base, err := url.Parse(strings.TrimSpace(baseRaw))
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		return "", errors.New("invalid base URL")
	}
	value, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || strings.TrimSpace(raw) == "" {
		return "", errors.New("invalid resource URL")
	}
	resolved := base.ResolveReference(value)
	if resolved.Scheme != "http" && resolved.Scheme != "https" {
		return "", errors.New("unsupported URL scheme")
	}
	if !strings.EqualFold(resolved.Host, base.Host) {
		return "", errors.New("cross-host URL rejected")
	}
	resolved.Fragment = ""
	return resolved.String(), nil
}

func canonicalResourceURL(baseRaw, href string) (string, string, error) {
	resolved, err := resolveSameHostURL(baseRaw, href)
	if err != nil {
		return "", "", err
	}
	parsed, err := url.Parse(resolved)
	if err != nil {
		return "", "", errors.New("invalid resource URL")
	}
	resourceID := resourceIDFromPath(parsed.Path)
	if resourceID == "" {
		return "", "", errors.New("resource ID is unavailable")
	}
	parsed.RawQuery = ""
	parsed.ForceQuery = false
	parsed.Fragment = ""
	return parsed.String(), resourceID, nil
}

func canonicalDetailURL(raw string) (string, string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return "", "", errors.New("invalid detail URL")
	}
	resourceID := resourceIDFromPath(parsed.Path)
	if resourceID == "" {
		return "", "", errors.New("resource ID is unavailable")
	}
	parsed.RawQuery = ""
	parsed.ForceQuery = false
	parsed.Fragment = ""
	return parsed.String(), resourceID, nil
}

func resourceIDFromPath(path string) string {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	for index := 0; index+1 < len(parts); index++ {
		if strings.EqualFold(parts[index], "resources") && strings.TrimSpace(parts[index+1]) != "" {
			return parts[index+1]
		}
	}
	return ""
}

func nextListPageURL(currentURL string, doc *goquery.Document) (string, error) {
	current, err := url.Parse(strings.TrimSpace(currentURL))
	if err != nil {
		return "", errors.New("invalid current list URL")
	}
	query := current.Query()
	currentPage := 1
	if rawPage := strings.TrimSpace(query.Get("page")); rawPage != "" {
		currentPage, err = strconv.Atoi(rawPage)
		if err != nil || currentPage < 1 {
			return "", errors.New("invalid current list page")
		}
	}
	nextPage := 0
	doc.Find("div.pg button.pg-n").Each(func(_ int, button *goquery.Selection) {
		page, err := strconv.Atoi(cleanText(button.Text()))
		if err != nil || page <= currentPage {
			return
		}
		if nextPage == 0 || page < nextPage {
			nextPage = page
		}
	})
	if nextPage == 0 {
		return "", nil
	}
	query.Set("page", strconv.Itoa(nextPage))
	current.RawQuery = query.Encode()
	current.Fragment = ""
	return current.String(), nil
}

func cleanText(value string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(value)), " ")
}

func uniqueWarnings(values []string) []string {
	seen := make(map[string]bool)
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

func uniqueStrings(values []string) []string {
	return uniqueWarnings(values)
}

func mergeWarnings(destination []string, source ...string) []string {
	return uniqueWarnings(append(append([]string(nil), destination...), source...))
}

func requestHeaders(cookie string) map[string]string {
	headers := map[string]string{"User-Agent": userAgent}
	if cookie != "" {
		headers["Cookie"] = cookie
	}
	return headers
}

func contentHashFor(post domain.ContentPost, resources []domain.Resource) string {
	parts := []string{cleanText(post.Title), cleanText(post.BodyText)}
	for _, resource := range resources {
		parts = append(parts,
			resource.AssetType,
			strings.ToLower(strings.TrimSpace(resource.URIHash)),
			resource.DedupHash(),
			strings.TrimSpace(resource.Attachment),
		)
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

func codesFor(post *domain.ContentPost, resources []domain.Resource) (string, []string, []string) {
	parts := []string{post.Title, post.BodyText}
	for _, resource := range resources {
		if resource.Attachment != "" {
			parts = append(parts, resource.Attachment)
		}
	}
	codes := collapseEquivalentCodes(uniqueStrings(match.ExtractCodes(strings.Join(parts, "\n"))))
	switch len(codes) {
	case 0:
		return "", nil, []string{"no_code"}
	case 1:
		return codes[0], nil, nil
	default:
		return "", codes, []string{"ambiguous_codes"}
	}
}

// collapseEquivalentCodes treats zero-padded numeric suffixes as the same
// production code (for example MFYD-114 and MFYD-00114). It deliberately does
// not alter the global matcher or merge different numeric codes.
func collapseEquivalentCodes(codes []string) []string {
	order := make([]string, 0, len(codes))
	selected := make(map[string]string, len(codes))
	for _, code := range codes {
		key, _, ok := splitNumericCodeSuffix(code)
		if !ok {
			key = code
		}
		current, exists := selected[key]
		if !exists {
			order = append(order, key)
			selected[key] = code
			continue
		}
		if preferredCodeDisplay(code, current) {
			selected[key] = code
		}
	}
	out := make([]string, 0, len(order))
	for _, key := range order {
		out = append(out, selected[key])
	}
	return out
}

func splitNumericCodeSuffix(code string) (string, string, bool) {
	code = strings.TrimSpace(code)
	index := strings.LastIndexByte(code, '-')
	if index <= 0 || index == len(code)-1 {
		return "", "", false
	}
	digits := code[index+1:]
	for _, value := range digits {
		if value < '0' || value > '9' {
			return "", "", false
		}
	}
	canonicalDigits := strings.TrimLeft(digits, "0")
	if canonicalDigits == "" {
		canonicalDigits = "0"
	}
	return strings.ToUpper(code[:index+1]) + canonicalDigits, digits, true
}

func preferredCodeDisplay(candidate, current string) bool {
	_, candidateDigits, candidateOK := splitNumericCodeSuffix(candidate)
	_, currentDigits, currentOK := splitNumericCodeSuffix(current)
	if !candidateOK || !currentOK {
		return candidate < current
	}
	if len(candidateDigits) != len(currentDigits) {
		return len(candidateDigits) < len(currentDigits)
	}
	return candidate < current
}

var resourceLinkPattern = regexp.MustCompile(`(?i)(magnet:\?[^\s<>"']+|ed2k://\|file\|[^|\r\n]*\|[^|\r\n]*\|[^|\r\n]*\|/)`)

func redactResourceLinks(value string) string {
	value = resourceLinkPattern.ReplaceAllString(value, "[resource]")
	value = strings.ReplaceAll(value, "[resource] [resource]", "[resource]")
	return cleanText(value)
}

func dedupeResources(values []domain.Resource) []domain.Resource {
	seen := make(map[string]bool)
	out := make([]domain.Resource, 0, len(values))
	for _, resource := range values {
		key := strings.ToLower(strings.TrimSpace(resource.AssetType)) + "\x00" + strings.ToLower(strings.TrimSpace(resource.URIHash))
		if key == strings.ToLower(strings.TrimSpace(resource.AssetType))+"\x00" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, resource)
	}
	return out
}
