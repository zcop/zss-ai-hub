package tui

import (
	"cmp"
	"strings"
	"time"

	"zss.local/zai/internal/manager"
)

var orders = func() []string {
	keys := []string{"name", "role", "health", "short", "weekly"}
	for _, field := range optional {
		keys = append(keys, field.key)
		if field.weekKey != "" {
			keys = append(keys, field.weekKey)
		}
	}
	return keys
}()

func (d *dashboard) sortLabel() string {
	label := strings.ToUpper(orders[d.order])
	switch orders[d.order] {
	case "name":
		label = "PROFILE"
	case "short":
		label = "5H"
	case "week reset":
		label = "WEEKLY RESET"
	}
	return label + " " + d.arrow()
}

func (d *dashboard) visibleOrders() []string {
	shown := tableLayout(d.cols-1, d.extra).extra
	count := len(orders)
	for _, field := range optional[shown:] {
		count--
		if field.weekKey != "" {
			count--
		}
	}
	return orders[:count]
}

func (d *dashboard) ensureVisibleSort() {
	if d.order >= len(d.visibleOrders()) {
		d.order, d.reverse = 0, false
		d.update(d.catalog())
	}
}

// Keep priority profiles first. Within each group, missing or cached
// readings stay last and ties use ascending name order in both directions.
func (d *dashboard) compare(a, b manager.Profile, now time.Time) int {
	if a.Priority != b.Priority {
		if a.Priority {
			return -1
		}
		return 1
	}
	value := 0
	switch column := orders[d.order]; column {
	case "name":
		value = strings.Compare(a.Name, b.Name)
	case "role":
		value = cmp.Compare(d.role(a), d.role(b))
	case "health":
		value = strings.Compare(status(a, now), status(b, now))
	case "short", "weekly":
		return compareOptional(a, b, quotaLeft(a, column), quotaLeft(b, column), !d.reverse)
	case "checked", "5h reset", "week reset":
		left, right := sortTime(a, column, now), sortTime(b, column, now)
		if left.IsZero() != right.IsZero() {
			if left.IsZero() {
				return 1
			}
			return -1
		}
		value = left.Compare(right)
		if column == "checked" {
			value = -value // Age increases as the timestamp gets older.
		}
	case "refills":
		return compareOptional(a, b, refills(a), refills(b), !d.reverse)
	case "plan":
		return compareOptional(a, b, plan(a), plan(b), d.reverse)
	}
	if value == 0 {
		return strings.Compare(a.Name, b.Name)
	}
	if d.reverse {
		return -value
	}
	return value
}

func compareOptional[T cmp.Ordered](a, b manager.Profile, left, right *T, descending bool) int {
	switch {
	case left == nil && right != nil:
		return 1
	case right == nil && left != nil:
		return -1
	case left != nil && right != nil && *left != *right:
		if descending {
			return cmp.Compare(*right, *left)
		}
		return cmp.Compare(*left, *right)
	default:
		return strings.Compare(a.Name, b.Name)
	}
}

func sortTime(p manager.Profile, column string, now time.Time) time.Time {
	if column == "checked" {
		if p.Live != nil && !p.Live.CheckedAt.After(now) {
			return p.Live.CheckedAt
		}
	} else if !cachedQuota(p) {
		kind := "short"
		if column == "week reset" {
			kind = "weekly"
		}
		if t := window(p, kind).ResetAt; t != nil {
			return *t
		}
	}
	return time.Time{}
}

func quotaLeft(p manager.Profile, windowName string) *float64 {
	if cachedQuota(p) {
		return nil
	}
	return window(p, windowName).RemainingPercent
}

func refills(p manager.Profile) *int {
	if p.Quota == nil || cachedQuota(p) {
		return nil
	}
	return p.Quota.ResetCredits
}

func plan(p manager.Profile) *string {
	if p.Quota == nil || quotaIdentifier(p.Quota.Plan) == "-" {
		return nil
	}
	return &p.Quota.Plan
}
