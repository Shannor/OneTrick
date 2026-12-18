package bungie

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"oneTrick/clients/bungie"
	"oneTrick/core/domain"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultHTTPTimeout       = 30 * time.Second
	defaultBungiePlatformURL = "https://www.bungie.net/Platform"
	bungieAssetBaseURL       = "https://www.bungie.net"
	defaultMaxThrottleRetry  = 2
	defaultMaxBackoff        = 2 * time.Second
	defaultRetryBackoff      = 250 * time.Millisecond
)

const (
	componentCharacters            int32 = 200
	componentCharacterProgressions int32 = 202
	componentCharacterEquipment    int32 = 205
	componentItemInstances         int32 = 300
	componentItemPerks             int32 = 302
	componentItemStats             int32 = 304
	componentItemSockets           int32 = 305
	componentItemCommonData        int32 = 307
	componentTransitory            int32 = 1000
	componentMetrics               int32 = 1100
)

type OAuthRefresher interface {
	RefreshAccessToken(ctx context.Context, refreshToken string) (domain.OAuthToken, error)
}

type AuthCredentials struct {
	AccessToken  string
	RefreshToken string
	OnRefresh    func(domain.OAuthToken)
}

type authCredentialsKey struct{}

func WithAuthCredentials(ctx context.Context, creds AuthCredentials) context.Context {
	return context.WithValue(ctx, authCredentialsKey{}, creds)
}

func authCredentialsFromContext(ctx context.Context) (AuthCredentials, bool) {
	creds, ok := ctx.Value(authCredentialsKey{}).(AuthCredentials)
	return creds, ok
}

type clientConfig struct {
	baseURL         string
	refresher       OAuthRefresher
	maxRetries      int
	maxBackoff      time.Duration
	fallbackBackoff time.Duration
}

type ClientOption func(*clientConfig)

func WithBaseURL(baseURL string) ClientOption {
	return func(cfg *clientConfig) {
		if trimmed := strings.TrimSpace(baseURL); trimmed != "" {
			cfg.baseURL = trimmed
		}
	}
}

func WithOAuthRefresher(refresher OAuthRefresher) ClientOption {
	return func(cfg *clientConfig) {
		cfg.refresher = refresher
	}
}

func WithThrottleRetry(maxRetries int, maxBackoff time.Duration) ClientOption {
	return func(cfg *clientConfig) {
		cfg.maxRetries = max(0, maxRetries)
		if maxBackoff >= 0 {
			cfg.maxBackoff = maxBackoff
			if cfg.maxBackoff < cfg.fallbackBackoff {
				cfg.fallbackBackoff = cfg.maxBackoff
			}
		}
	}
}

func NewClient(apiKey string, httpClient *http.Client, opts ...ClientOption) (*bungie.ClientWithResponses, error) {
	cfg := clientConfig{
		baseURL:         defaultBungiePlatformURL,
		maxRetries:      defaultMaxThrottleRetry,
		maxBackoff:      defaultMaxBackoff,
		fallbackBackoff: defaultRetryBackoff,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	baseHC := http.Client{}
	if httpClient != nil {
		baseHC = *httpClient
	}
	transport := baseHC.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	baseHC.Transport = &bungieRoundTripper{
		base:            transport,
		refresher:       cfg.refresher,
		maxRetries:      cfg.maxRetries,
		maxBackoff:      cfg.maxBackoff,
		fallbackBackoff: cfg.fallbackBackoff,
	}

	return bungie.NewClientWithResponses(
		cfg.baseURL,
		bungie.WithHTTPClient(&baseHC),
		bungie.WithRequestEditorFn(func(_ context.Context, req *http.Request) error {
			req.Header.Set("X-API-KEY", apiKey)
			req.Header.Set("Accept", "application/json")
			if req.Header.Get("Content-Type") == "" {
				req.Header.Set("Content-Type", "application/json")
			}
			req.Header.Set("User-Agent", "oneTrick-backend")
			return nil
		}),
	)
}

type bungieRoundTripper struct {
	base            http.RoundTripper
	refresher       OAuthRefresher
	maxRetries      int
	maxBackoff      time.Duration
	fallbackBackoff time.Duration
}

func (rt *bungieRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx := req.Context()
	creds, hasCreds := authCredentialsFromContext(ctx)
	accessToken := creds.AccessToken
	refreshed := false

	for attempt := 0; ; attempt++ {
		cloned, ok := cloneReplayableRequest(req, attempt > 0)
		if !ok {
			return rt.base.RoundTrip(req)
		}
		if hasCreds && accessToken != "" && (cloned.Header.Get("Authorization") == "" || refreshed) {
			cloned.Header.Set("Authorization", "Bearer "+accessToken)
		}

		resp, err := rt.base.RoundTrip(cloned)
		if err != nil {
			return nil, err
		}

		if rt.shouldRefreshUnauthorized(resp, req, creds, hasCreds, refreshed) {
			refreshed = true
			newTok, refreshErr := rt.refresher.RefreshAccessToken(ctx, creds.RefreshToken)
			if refreshErr == nil && newTok.AccessToken != "" {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				accessToken = newTok.AccessToken
				if creds.OnRefresh != nil {
					creds.OnRefresh(newTok)
				}
				attempt--
				continue
			}
		}

		throttled, backoff, inspectErr := rt.inspectThrottle(resp)
		if inspectErr != nil {
			return resp, nil
		}
		if !throttled || attempt >= rt.maxRetries || !canReplayRequest(req) {
			return resp, nil
		}

		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()

		if err := sleepWithContext(ctx, backoff); err != nil {
			return nil, err
		}
	}
}

func (rt *bungieRoundTripper) shouldRefreshUnauthorized(
	resp *http.Response,
	req *http.Request,
	creds AuthCredentials,
	hasCreds bool,
	refreshed bool,
) bool {
	return resp.StatusCode == http.StatusUnauthorized &&
		!refreshed &&
		hasCreds &&
		creds.RefreshToken != "" &&
		rt.refresher != nil &&
		canReplayRequest(req)
}

func canReplayRequest(req *http.Request) bool {
	return req.Body == nil || req.Body == http.NoBody || req.GetBody != nil
}

func cloneReplayableRequest(req *http.Request, rewindBody bool) (*http.Request, bool) {
	cloned := req.Clone(req.Context())
	if !rewindBody || req.Body == nil || req.Body == http.NoBody {
		return cloned, true
	}
	if req.GetBody == nil {
		return nil, false
	}
	body, err := req.GetBody()
	if err != nil {
		return nil, false
	}
	cloned.Body = body
	return cloned, true
}

func (rt *bungieRoundTripper) inspectThrottle(resp *http.Response) (bool, time.Duration, error) {
	retryAfter := parseRetryAfterHeader(resp.Header.Get("Retry-After"))
	is429 := resp.StatusCode == http.StatusTooManyRequests

	if resp.Body == nil {
		if is429 {
			return true, rt.clampBackoff(retryAfter), nil
		}
		return false, 0, nil
	}
	ct := resp.Header.Get("Content-Type")
	if ct != "" && !strings.Contains(strings.ToLower(ct), "json") {
		if is429 {
			return true, rt.clampBackoff(retryAfter), nil
		}
		return false, 0, nil
	}

	raw, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(raw))
	if err != nil || len(raw) == 0 {
		if is429 {
			return true, rt.clampBackoff(retryAfter), nil
		}
		return false, 0, err
	}

	if resp.StatusCode == http.StatusOK && retryAfter == 0 && isHealthySuccessEnvelope(raw) {
		return false, 0, nil
	}
	var env bungieEnvelope
	if unmarshalErr := json.Unmarshal(raw, &env); unmarshalErr != nil {
		if is429 {
			return true, rt.clampBackoff(retryAfter), nil
		}
		return false, 0, nil
	}
	if env.ThrottleSeconds != nil && *env.ThrottleSeconds > 0 {
		retryAfter = max(retryAfter, time.Duration(*env.ThrottleSeconds)*time.Second)
	}
	if is429 || isThrottleEnvelope(env) {
		return true, rt.clampBackoff(retryAfter), nil
	}
	return false, 0, nil
}

func parseRetryAfterHeader(raw string) time.Duration {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0
	}
	if secs, err := strconv.Atoi(trimmed); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(trimmed); err == nil {
		if wait := time.Until(t); wait > 0 {
			return wait
		}
	}
	return 0
}

const envelopeEdgeScanBytes = 512

var (
	jsonErrorCodeKey       = []byte(`"ErrorCode"`)
	jsonThrottleSecondsKey = []byte(`"ThrottleSeconds"`)
)

// isHealthySuccessEnvelope avoids lexing 100-600 KB GetProfile/PGCR bodies via json.Unmarshal
// on healthy HTTP 200 responses by inspecting the leading/trailing envelope fields first.
func isHealthySuccessEnvelope(raw []byte) bool {
	code, ok := findEnvelopeInt(raw, jsonErrorCodeKey)
	if !ok || code != bungieErrorCodeSuccess {
		return false
	}
	if throttle, tok := findEnvelopeInt(raw, jsonThrottleSecondsKey); tok {
		return throttle <= 0
	}
	return !bytes.Contains(raw, jsonThrottleSecondsKey)
}

func findEnvelopeInt(raw, key []byte) (int32, bool) {
	if len(raw) > envelopeEdgeScanBytes {
		if v, ok := parseIntAfterKey(raw[:envelopeEdgeScanBytes], key); ok {
			return v, true
		}
		if v, ok := parseIntAfterKey(raw[len(raw)-envelopeEdgeScanBytes:], key); ok {
			return v, true
		}
	}
	return parseIntAfterKey(raw, key)
}

func parseIntAfterKey(buf, key []byte) (int32, bool) {
	idx := bytes.Index(buf, key)
	if idx < 0 {
		return 0, false
	}
	i := idx + len(key)
	for i < len(buf) && isJSONSpace(buf[i]) {
		i++
	}
	if i >= len(buf) || buf[i] != ':' {
		return 0, false
	}
	i++
	for i < len(buf) && isJSONSpace(buf[i]) {
		i++
	}
	neg := false
	if i < len(buf) && buf[i] == '-' {
		neg = true
		i++
	}
	start := i
	var n int64
	for i < len(buf) && buf[i] >= '0' && buf[i] <= '9' {
		n = n*10 + int64(buf[i]-'0')
		if n > 1<<30 {
			return 0, false
		}
		i++
	}
	if i == start {
		return 0, false
	}
	for i < len(buf) && isJSONSpace(buf[i]) {
		i++
	}
	if i >= len(buf) || (buf[i] != ',' && buf[i] != '}') {
		return 0, false
	}
	if neg {
		n = -n
	}
	return int32(n), true
}

func isJSONSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

func (rt *bungieRoundTripper) clampBackoff(requested time.Duration) time.Duration {
	d := requested
	if d <= 0 {
		d = rt.fallbackBackoff
	}
	if d > rt.maxBackoff {
		d = rt.maxBackoff
	}
	return d
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func formatBungieURL(path string) string {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://") {
		return trimmed
	}
	if strings.HasPrefix(trimmed, "/") {
		return bungieAssetBaseURL + trimmed
	}
	return bungieAssetBaseURL + "/" + trimmed
}

func formatBungieOptionalURL(path *string) string {
	if path == nil {
		return ""
	}
	return formatBungieURL(*path)
}

func activityModeTypeToString(modeType *bungie.CurrentActivityModeType) string {
	if modeType == nil {
		return "Unknown"
	}
	switch *modeType {
	case bungie.CurrentActivityModeTypeControl:
		return "Control"
	case bungie.CurrentActivityModeTypeIronBannerZoneControl:
		return "Iron Banner Zone Control"
	case bungie.CurrentActivityModeTypeIronBannerControl:
		return "Iron Banner Control"
	case bungie.CurrentActivityModeTypeZoneControl:
		return "Zone Control"
	case bungie.CurrentActivityModeTypeControlCompetitive:
		return "Control Competitive"
	case bungie.CurrentActivityModeTypeControlQuickplay:
		return "Control Quickplay"
	case bungie.CurrentActivityModeTypePrivateMatchesControl:
		return "Private Matches Control"
	case bungie.CurrentActivityModeTypeAllDoubles:
		return "Doubles"
	case bungie.CurrentActivityModeTypeAllPvE:
		return "PvE"
	case bungie.CurrentActivityModeTypeAllPvP:
		return "PvP"
	case bungie.CurrentActivityModeTypeClash:
		return "Clash"
	case bungie.CurrentActivityModeTypeClashQuickplay:
		return "Clash Quickplay"
	case bungie.CurrentActivityModeTypeClashCompetitive:
		return "Clash Competitive"
	case bungie.CurrentActivityModeTypeIronBannerRift:
		return "Iron Banner Rift"
	case bungie.CurrentActivityModeTypeRift:
		return "Rift"
	case bungie.CurrentActivityModeTypeIronBannerClash:
		return "Iron Banner Clash"
	case bungie.CurrentActivityModeTypeIronBannerSupremacy:
		return "Iron Banner Tribute / Supremacy"
	case bungie.CurrentActivityModeTypePrivateMatchesSurvival:
		return "Private Matches Survival"
	case bungie.CurrentActivityModeTypeTrialsSurvival:
		return "Trials Survival"
	case bungie.CurrentActivityModeTypeTrialsCountdown:
		return "Trials Countdown"
	case bungie.CurrentActivityModeTypeRaid:
		return "Raid"
	case bungie.CurrentActivityModeTypeNightfall:
		return "Nightfall"
	case bungie.CurrentActivityModeTypeGambit:
		return "Gambit"
	case bungie.CurrentActivityModeTypeIronBanner:
		return "Iron Banner"
	case bungie.CurrentActivityModeTypeTrialsOfOsiris:
		return "Trials of Osiris"
	case bungie.CurrentActivityModeTypeSurvival:
		return "Survival"
	default:
		return "Unknown"
	}
}

func transformTeams(teams *[]bungie.TeamEntry) []domain.Team {
	if teams == nil || *teams == nil {
		return nil
	}
	result := make([]domain.Team, 0, len(*teams))
	for _, team := range *teams {
		if team.TeamID == nil {
			continue
		}
		t := domain.Team{
			ID: strconv.Itoa(int(*team.TeamID)),
		}
		if team.TeamName != nil {
			t.TeamName = *team.TeamName
		}
		if team.Score != nil && team.Score.Basic != nil && team.Score.Basic.DisplayValue != nil {
			t.Score = *team.Score.Basic.DisplayValue
		}
		if team.Standing != nil && team.Standing.Basic != nil && team.Standing.Basic.DisplayValue != nil {
			t.Standing = *team.Standing.Basic.DisplayValue
		}
		result = append(result, t)
	}
	return result
}

func parseOptionalInt64(value *string) *int64 {
	if value == nil || *value == "" {
		return nil
	}
	parsed, err := strconv.ParseInt(*value, 10, 64)
	if err != nil {
		return nil
	}
	return &parsed
}

func toDomainStatPair(pair *bungie.HistoricalStatsValuePair) domain.StatValuePair {
	if pair == nil {
		return domain.StatValuePair{}
	}
	var val float64
	if pair.Value != nil {
		val = *pair.Value
	}
	var disp string
	if pair.DisplayValue != nil {
		disp = *pair.DisplayValue
	}
	return domain.StatValuePair{
		Value:        val,
		DisplayValue: disp,
		Present:      true,
	}
}

func toDomainFireteamStatPair(pair *bungie.HistoricalStatsValuePair) domain.StatValuePair {
	if pair == nil {
		return domain.StatValuePair{}
	}
	if pair.Value != nil {
		return toDomainStatPair(pair)
	}
	if pair.DisplayValue == nil {
		return domain.StatValuePair{}
	}
	disp := strings.TrimSpace(*pair.DisplayValue)
	parsed, err := strconv.ParseUint(disp, 10, 64)
	if err != nil {
		return domain.StatValuePair{}
	}
	return domain.StatValuePair{
		Value:        float64(parsed),
		DisplayValue: disp,
		Present:      true,
	}
}

func toDomainPlayerStats(vals map[string]bungie.HistoricalStatsValue) domain.PlayerStats {
	var ps domain.PlayerStats
	for key, val := range vals {
		if val.Basic == nil {
			continue
		}
		pair := toDomainStatPair(val.Basic)
		switch key {
		case "kills":
			ps.Kills = pair
		case "assists":
			ps.Assists = pair
		case "deaths":
			ps.Deaths = pair
		case "killsDeathsRatio":
			ps.KD = pair
		case "killsDeathsAssists":
			ps.KDA = pair
		case "standing":
			if val.Basic.Value != nil {
				ps.Standing = pair
			}
		case "team":
			if val.Basic.Value != nil {
				ps.Team = pair
			}
		case "fireteamId":
			ps.FireteamID = toDomainFireteamStatPair(val.Basic)
		case "timePlayedSeconds":
			ps.TimePlayed = pair
		}
	}
	return ps
}

func toDomainUniqueStats(vals map[string]bungie.HistoricalStatsValue) map[string]domain.UniqueStatValue {
	out := make(map[string]domain.UniqueStatValue, len(vals))
	for key, val := range vals {
		if val.Basic == nil {
			continue
		}
		var name string
		if val.StatId != nil {
			name = *val.StatId
		}
		out[key] = domain.UniqueStatValue{
			Name:       name,
			Basic:      toDomainStatPair(val.Basic),
			PGA:        toDomainStatPair(val.Pga),
			Weighted:   toDomainStatPair(val.Weighted),
			ActivityID: parseOptionalInt64(val.ActivityId),
		}
	}
	return out
}
