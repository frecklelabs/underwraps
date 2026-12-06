package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

const userInfoLimit = 64 << 10

func validUserInfoURL(issuer, endpoint, discovered string) bool {
	issuerURL, issuerErr := url.Parse(issuer)
	endpointURL, endpointErr := url.Parse(endpoint)
	return issuerErr == nil && endpointErr == nil && endpoint == discovered &&
		endpointURL.Scheme == "https" && endpointURL.Host != "" && endpointURL.Host == issuerURL.Host &&
		endpointURL.User == nil && endpointURL.Path != "" && !strings.ContainsAny(endpoint, "?#")
}

func (s *Server) userInfoCaller(ctx context.Context, raw string) (principal, mcpRefusal) {
	if !accessTokenType(raw) {
		return principal{}, mcpTokenType
	}
	p, token, err := s.normalize(ctx, raw, s.mcpVerifier, false)
	if err != nil {
		return principal{}, mcpTokenValidation
	}
	if !slices.Contains(token.Audience, s.cfg.Issuer) {
		return principal{}, mcpIssuerAudience
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.cfg.MCPUserInfoURL, nil)
	if err != nil {
		return principal{}, mcpUserInfoRequest
	}
	req.Header.Set("Authorization", "Bearer "+raw)
	req.Header.Set("Accept", "application/json")
	client := *s.httpClient
	client.Jar = nil
	resp, err := client.Do(req)
	if err != nil {
		return principal{}, mcpUserInfoRequest
	}
	defer resp.Body.Close()
	mediaType, _, _ := strings.Cut(resp.Header.Get("Content-Type"), ";")
	if resp.StatusCode != http.StatusOK || !strings.EqualFold(strings.TrimSpace(mediaType), "application/json") {
		return principal{}, mcpUserInfoResponse
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, userInfoLimit+1))
	if err != nil || len(body) > userInfoLimit {
		return principal{}, mcpUserInfoResponse
	}
	claims := uniqueJSONObject(body)
	var subject string
	if json.Unmarshal(claims["sub"], &subject) != nil || subject != p.Identity.Subject ||
		json.Unmarshal(claims[s.cfg.GroupsClaim], &p.Groups) != nil || p.Groups == nil || len(p.Groups) > 100 {
		return principal{}, mcpUserInfoIdentity
	}
	for _, group := range p.Groups {
		if group == "" || strings.TrimSpace(group) != group || len(group) > 256 {
			return principal{}, mcpUserInfoIdentity
		}
	}
	if ctx.Err() != nil || !s.clock().Before(p.Expiry) {
		return principal{}, mcpUserInfoExpired
	}
	return p, mcpAuthenticated
}

func accessTokenType(raw string) bool {
	if strings.Count(raw, ".") != 2 || strings.IndexFunc(raw, func(char rune) bool {
		return !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '-' || char == '_' || char == '.')
	}) >= 0 {
		return false
	}
	protected, _, _ := strings.Cut(raw, ".")
	header, err := base64.RawURLEncoding.DecodeString(protected)
	if err != nil {
		return false
	}
	var typ string
	return json.Unmarshal(uniqueJSONObject(header)["typ"], &typ) == nil &&
		(strings.EqualFold(typ, "at+jwt") || strings.EqualFold(typ, "application/at+jwt"))
}

func uniqueJSONObject(raw []byte) map[string]json.RawMessage {
	if len(strings.ToValidUTF8(string(raw), "")) != len(raw) {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if start, err := dec.Token(); err != nil || start != json.Delim('{') {
		return nil
	}
	fields := make(map[string]json.RawMessage)
	for dec.More() {
		key, err := dec.Token()
		name, ok := key.(string)
		if err != nil || !ok || fields[name] != nil {
			return nil
		}
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			return nil
		}
		fields[name] = value
	}
	if end, err := dec.Token(); err != nil || end != json.Delim('}') {
		return nil
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil
	}
	return fields
}
