// Package memory adapts authenticated model calls to private file notes.
package memory

import (
	"context"
	"fmt"
	"unicode/utf8"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/requestctx"
	"github.com/jonahgcarpenter/oswald-ai/internal/session/memory/files"
	"github.com/jonahgcarpenter/oswald-ai/internal/tools/governance"
)

// NewHandler returns the model-facing private file memory mutation handler.
func NewHandler(store *files.Store) func(context.Context, map[string]interface{}) (governance.Result, error) {
	return func(ctx context.Context, args map[string]interface{}) (governance.Result, error) {
		if err := ctx.Err(); err != nil {
			return governance.Result{}, err
		}
		principal, ok := requestctx.PrincipalFromContext(ctx)
		if !ok || !principal.Authenticated() {
			return governance.Result{}, errAuthRequired
		}
		if store == nil {
			return governance.Result{}, errStoreDown
		}
		target, ok := args["target"].(string)
		if !ok || (target != "user" && target != "memory") {
			return governance.Result{}, errTargetShape
		}
		var ops []files.Operation
		if raw, exists := args["operations"]; exists {
			if len(args) != 2 {
				return governance.Result{}, errMixedOps
			}
			items, ok := raw.([]interface{})
			if !ok || len(items) == 0 || len(items) > 20 {
				return governance.Result{}, errOpsInvalid
			}
			for _, value := range items {
				item, ok := value.(map[string]interface{})
				if !ok {
					return governance.Result{}, errOpInvalid
				}
				op, err := decodeOperation(item)
				if err != nil {
					return governance.Result{}, err
				}
				ops = append(ops, op)
			}
		} else {
			item := make(map[string]interface{}, len(args)-1)
			for key, value := range args {
				if key != "target" {
					item[key] = value
				}
			}
			op, err := decodeOperation(item)
			if err != nil {
				return governance.Result{}, err
			}
			ops = []files.Operation{op}
		}
		content, err := store.Apply(ctx, principal.CanonicalUserID, target, ops)
		if err != nil {
			return governance.Result{}, fmt.Errorf("memory: %w", err)
		}
		limit := 2200
		if target == "user" {
			limit = 1375
		}
		return governance.Result{Content: fmt.Sprintf("Memory updated (current/limit chars: %d/%d).\n%s", utf8.RuneCountInString(content), limit, content), Outcome: governance.OutcomeProductive}, nil
	}
}

func decodeOperation(item map[string]interface{}) (files.Operation, error) {
	var op files.Operation
	for key := range item {
		if key != "action" && key != "content" && key != "new_text" && key != "old_text" {
			return op, errUnknownField
		}
	}
	action, ok := item["action"].(string)
	if !ok {
		return op, errActionInvalid
	}
	op.Action = action
	for key, raw := range item {
		if key == "action" {
			continue
		}
		value, ok := raw.(string)
		if !ok {
			return op, errTextType
		}
		switch key {
		case "content":
			op.Content = value
		case "new_text":
			if _, hasContent := item["content"]; !hasContent {
				op.Content = value
			}
		case "old_text":
			op.OldText = value
		}
	}
	_, hasContent := item["content"]
	_, hasNewText := item["new_text"]
	switch action {
	case "add":
		if !hasContent || hasNewText || op.OldText != "" {
			return op, errAddShape
		}
	case "replace":
		if (!hasContent && !hasNewText) || op.OldText == "" {
			return op, errReplaceShape
		}
	case "remove":
		if hasContent || hasNewText || op.OldText == "" {
			return op, errRemoveShape
		}
	default:
		return op, errActionShape
	}
	return op, nil
}
