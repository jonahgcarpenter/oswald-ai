package mcp

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	maxProviderIdentifierBytes   = 64
	maxToolDescriptionRuneCount  = 1000
	maxParamDescriptionRuneCount = 500
	maxEnumValueCount            = 100
	maxEnumValueRuneCount        = 200
	maxEnumTotalRuneCount        = 4000
)

func validateProviderIdentifier(name string) error {
	if len(name) == 0 || len(name) > maxProviderIdentifierBytes {
		return fmt.Errorf("identifier must contain 1-%d bytes: %w", maxProviderIdentifierBytes, errIdentLength)
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if i == 0 {
			if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && c != '_' {
				return errIdentStart
			}
			continue
		}
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '_' && c != '-' {
			return errIdentChars
		}
	}
	return nil
}

type hostnameResolver interface {
	LookupHost(ctx context.Context, host string) ([]string, error)
}

func validateServerName(name string) error {
	if len(name) < 2 || len(name) > 40 {
		return errNameLength
	}
	for i, r := range name {
		if i == 0 {
			if r < 'a' || r > 'z' {
				return errNameStart
			}
			continue
		}
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' {
			return errNameChars
		}
	}
	if isReservedServerName(name) {
		return fmt.Errorf("server name %q is reserved: %w", name, errNameReserved)
	}
	return nil
}

func normalizeCatalogDescription(description string, maxRunes int) string {
	description = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) {
			return ' '
		}
		return r
	}, description)
	description = strings.Join(strings.Fields(description), " ")
	runes := []rune(description)
	if len(runes) > maxRunes {
		description = strings.TrimSpace(string(runes[:maxRunes]))
	}
	return description
}

func safeCatalogEnum(values []string) []string {
	if len(values) == 0 || len(values) > maxEnumValueCount {
		return nil
	}
	totalRunes := 0
	for _, value := range values {
		runeCount := utf8.RuneCountInString(value)
		if runeCount > maxEnumValueRuneCount {
			return nil
		}
		totalRunes += runeCount
		if totalRunes > maxEnumTotalRuneCount {
			return nil
		}
		for _, r := range value {
			if unicode.IsControl(r) || unicode.In(r, unicode.Cf) {
				return nil
			}
		}
	}
	return append([]string(nil), values...)
}

func isReservedServerName(name string) bool {
	return strings.EqualFold(strings.TrimSpace(name), "soul")
}

func isReservedToolName(name string) bool {
	server, _, ok := splitToolName(name)
	return ok && isReservedServerName(server)
}

func validateScope(scope, ownerUserID string) error {
	switch scope {
	case ScopeGlobal:
		if strings.TrimSpace(ownerUserID) != "" {
			return errGlobalOwner
		}
	case ScopeUser:
		if strings.TrimSpace(ownerUserID) == "" {
			return errValidateOwner
		}
	default:
		return fmt.Errorf("unsupported MCP server scope %q: %w", scope, errValidateScope)
	}
	return nil
}

func parseAndValidateURL(ctx context.Context, rawURL string, resolver hostnameResolver) (*url.URL, error) {
	rawURL = strings.TrimSpace(rawURL)
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("parse MCP server URL: %w", err)
	}
	if parsed.Scheme != "https" && parsed.Scheme != "http" {
		return nil, errValidateScheme
	}
	if parsed.Hostname() == "" {
		return nil, errValidateHostMiss
	}
	if parsed.User != nil {
		return nil, errValidateUserinfo
	}
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	addrs, err := resolver.LookupHost(lookupCtx, parsed.Hostname())
	if err != nil {
		return nil, fmt.Errorf("resolve MCP server host: %w", err)
	}
	if len(addrs) == 0 {
		return nil, errValidateHost
	}
	// Local HTTP endpoints are operator configuration: any resolved address,
	// including private and loopback ranges, is accepted once it resolves.
	return parsed, nil
}
