package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"yreader/backend/internal/repository"
)

// ErrInvalidRegex 表示替换规则的 pattern 不是合法正则。
var ErrInvalidRegex = errors.New("invalid regex pattern")

const (
	maxReplacePatternBytes     = 1024
	maxReplaceReplacementBytes = 1024
	maxReplaceNameRunes        = 128
	maxReplaceGroupRunes       = 64
)

// ReplaceRuleInput 是新建/更新替换规则的业务入参。
type ReplaceRuleInput struct {
	Name        string
	GroupName   string
	Pattern     string
	Replacement string
	Scope       string
	IsEnabled   bool
	OrderIndex  int32
}

// ReplaceRuleService 负责替换规则的 CRUD。
type ReplaceRuleService struct {
	pool *pgxpool.Pool
	repo *repository.ReplaceRuleRepository
	log  *slog.Logger
}

// NewReplaceRuleService 构造 ReplaceRuleService。
func NewReplaceRuleService(pool *pgxpool.Pool, log *slog.Logger) *ReplaceRuleService {
	if log == nil {
		log = slog.Default()
	}
	return &ReplaceRuleService{pool: pool, repo: repository.NewReplaceRuleRepository(), log: log}
}

func validateReplaceRuleInput(in *ReplaceRuleInput) error {
	for _, field := range []string{in.Name, in.GroupName, in.Pattern, in.Replacement} {
		if strings.IndexByte(field, 0) >= 0 {
			return fmt.Errorf("%w: replacement rule contains NUL", repository.ErrInvalidArgument)
		}
	}
	in.Name = strings.TrimSpace(in.Name)
	in.GroupName = strings.TrimSpace(in.GroupName)
	if in.Name == "" {
		return fmt.Errorf("%w: name is required", repository.ErrInvalidArgument)
	}
	if utf8.RuneCountInString(in.Name) > maxReplaceNameRunes {
		return fmt.Errorf("%w: name exceeds %d characters", repository.ErrInvalidArgument, maxReplaceNameRunes)
	}
	if utf8.RuneCountInString(in.GroupName) > maxReplaceGroupRunes {
		return fmt.Errorf("%w: group_name exceeds %d characters", repository.ErrInvalidArgument, maxReplaceGroupRunes)
	}
	if in.Pattern == "" {
		return fmt.Errorf("%w: pattern is required", repository.ErrInvalidArgument)
	}
	if len(in.Pattern) > maxReplacePatternBytes {
		return fmt.Errorf("%w: pattern exceeds %d bytes", repository.ErrInvalidArgument, maxReplacePatternBytes)
	}
	if len(in.Replacement) > maxReplaceReplacementBytes {
		return fmt.Errorf("%w: replacement exceeds %d bytes", repository.ErrInvalidArgument, maxReplaceReplacementBytes)
	}
	if _, err := regexp.Compile(in.Pattern); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidRegex, err)
	}
	switch in.Scope {
	case "", "content", "title", "all":
	default:
		return fmt.Errorf("%w: invalid scope %q", repository.ErrInvalidArgument, in.Scope)
	}
	return nil
}

// List 返回规则列表；enabled 为 nil 表示不过滤。
func (s *ReplaceRuleService) List(ctx context.Context, userID uuid.UUID, enabled *bool) ([]*repository.ReplaceRule, error) {
	items, err := s.repo.List(ctx, s.pool, userID, enabled)
	if err != nil {
		return nil, fmt.Errorf("list replace rules: %w", err)
	}
	if items == nil {
		items = []*repository.ReplaceRule{}
	}
	return items, nil
}

// Create 新建规则。
func (s *ReplaceRuleService) Create(ctx context.Context, userID uuid.UUID, in ReplaceRuleInput) (*repository.ReplaceRule, error) {
	if err := validateReplaceRuleInput(&in); err != nil {
		return nil, err
	}
	rule := &repository.ReplaceRule{
		UserID:      userID,
		Name:        in.Name,
		GroupName:   in.GroupName,
		Pattern:     in.Pattern,
		Replacement: in.Replacement,
		Scope:       in.Scope,
		IsEnabled:   in.IsEnabled,
		OrderIndex:  in.OrderIndex,
	}
	if rule.GroupName == "" {
		rule.GroupName = "默认"
	}
	if rule.Scope == "" {
		rule.Scope = "content"
	}
	if err := s.repo.Create(ctx, s.pool, rule); err != nil {
		return nil, fmt.Errorf("create replace rule: %w", err)
	}
	return rule, nil
}

// Update 更新规则；不存在返回 ErrNotFound。
func (s *ReplaceRuleService) Update(ctx context.Context, userID, ruleID uuid.UUID, in ReplaceRuleInput) (*repository.ReplaceRule, error) {
	if err := validateReplaceRuleInput(&in); err != nil {
		return nil, err
	}
	rule := &repository.ReplaceRule{
		ID:          ruleID,
		UserID:      userID,
		Name:        in.Name,
		GroupName:   in.GroupName,
		Pattern:     in.Pattern,
		Replacement: in.Replacement,
		Scope:       in.Scope,
		IsEnabled:   in.IsEnabled,
		OrderIndex:  in.OrderIndex,
	}
	if err := s.repo.Update(ctx, s.pool, rule); err != nil {
		return nil, err
	}
	return rule, nil
}

// Delete 删除规则；不存在返回 ErrNotFound。
func (s *ReplaceRuleService) Delete(ctx context.Context, userID, ruleID uuid.UUID) error {
	return s.repo.Delete(ctx, s.pool, userID, ruleID)
}

// Compile the title rules once per directory. Body rules keep the repository's
// stable (order_index, id) ordering and are the only input to body fingerprints.
type titleRule struct {
	pattern     *regexp.Regexp
	replacement string
}

func readingRules(ctx context.Context, q repository.Querier, userID uuid.UUID) ([]*repository.ReplaceRule, []titleRule, error) {
	rules, err := repository.NewReplaceRuleRepository().ListForReading(ctx, q, userID)
	if err != nil {
		return nil, nil, err
	}
	// ListEnabledForContent uses an empty (non-nil) slice. Match its cache
	// fingerprint when no body rule applies, including after an override trial.
	body := make([]*repository.ReplaceRule, 0, len(rules))
	var titles []titleRule
	remaining := repository.MaxReadingRules
	for _, rule := range rules {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		if len(body) < repository.MaxReadingRules && (rule.Scope == "content" || rule.Scope == "all") {
			body = append(body, rule)
		}
		if remaining == 0 || (rule.Scope != "title" && rule.Scope != "all") {
			continue
		}
		remaining--
		if rule.Pattern == "" || len(rule.Pattern) > maxReplacePatternBytes || len(rule.Replacement) > maxReplaceReplacementBytes {
			continue
		}
		re, err := regexp.Compile(rule.Pattern)
		if err == nil {
			titles = append(titles, titleRule{re, rule.Replacement})
		}
	}
	return body, titles, nil
}

const maxDisplayTitleBytes = 4096

// Display only. Never rewrite stored titles, relocation keys or chapter URLs.
func displayTitle(ctx context.Context, raw string, rules []titleRule) (*string, error) {
	if len(rules) == 0 || len(raw) > maxDisplayTitleBytes {
		return nil, ctx.Err()
	}
	title := raw
	for _, rule := range rules[:min(len(rules), repository.MaxReadingRules)] {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		next, matched, capped := replaceBounded(rule.pattern, title, rule.replacement, maxDisplayTitleBytes)
		if matched && !capped {
			title = next
		}
	}
	if title == raw || strings.TrimSpace(title) == "" {
		return nil, ctx.Err()
	}
	return &title, nil
}
