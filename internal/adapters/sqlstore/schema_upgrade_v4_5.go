package sqlstore

import (
	"fmt"

	"gorm.io/gorm"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
)

// The 4.5 release line's data migrations, kept together (ADR 0046 §3): which
// relay lines follow their node's labels, and the groups whose empty condition
// used to select every node. Neither changes what any group may use.
//
// Both decide by content, not by a completion marker. This version always
// writes FollowNode and never writes an empty condition with a mode other than
// "any", so what they look for can only have been written by an older version,
// also one the panel was rolled back to for a while.
//
// Delete this file, its test file and the migrateV4_5 call once upgrades from
// releases before 4.5.0 are no longer supported.

// migrateV4_5 runs the 4.5 line's migrations. Each is repeatable. It runs after
// migrateV4_2, which gives lines older than labels the node's values first.
func migrateV4_5(db *gorm.DB) error {
	for _, step := range []func(*gorm.DB) error{
		settleFollowNode,
		keepEmptyConditionsMatchingAll,
	} {
		if err := step(db); err != nil {
			return err
		}
	}
	return nil
}

// settleFollowNode marks a line that carries its node's labels as following
// the node and any other as having its own. Labels are not touched. The write
// is a compare-and-swap on the exact text read: a replica starting at the same
// time makes this start fail and be retried.
func settleFollowNode(db *gorm.DB) error {
	var rows []struct {
		ID     int64
		Region string
		Tags   jsonStrings
		Relays string
	}
	if err := db.Table("nodes").Select("id, region, tags, relays").Where("relays IS NOT NULL AND relays <> '' AND relays <> '[]'").Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		var lines jsonRelays
		if err := lines.Scan(row.Relays); err != nil {
			return fmt.Errorf("following lines of node %d: %w", row.ID, err)
		}
		changed := false
		for i := range lines {
			if lines[i].FollowNode != nil {
				continue
			}
			follow := domain.SameLineLabels(lines[i].Region, lines[i].Tags, row.Region, row.Tags)
			lines[i].FollowNode, changed = &follow, true
		}
		if !changed {
			continue
		}
		result := db.Table("nodes").Where("id = ? AND relays = ?", row.ID, row.Relays).Update("relays", lines)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return fmt.Errorf("lines of node %d changed concurrently; retry startup", row.ID)
		}
	}
	return nil
}

// keepEmptyConditionsMatchingAll turns a group with no condition into a
// match-all one where the old matcher gave it every node: any mode but "any".
func keepEmptyConditionsMatchingAll(db *gorm.DB) error {
	var rows []struct {
		ID        int64
		TagFilter *string
	}
	if err := db.Table("groups_").Select("id, tag_filter").Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		var filter jsonTagFilter
		same := db.Table("groups_").Where("id = ?", row.ID)
		if row.TagFilter == nil {
			same = same.Where("tag_filter IS NULL")
		} else {
			same = same.Where("tag_filter = ?", *row.TagFilter)
			if *row.TagFilter != "" {
				if err := filter.Scan(*row.TagFilter); err != nil {
					return fmt.Errorf("condition of group %d: %w", row.ID, err)
				}
			}
		}
		if !domain.TagFilter(filter).Empty() || filter.Mode == "any" {
			continue
		}
		filter.All = true
		result := same.Update("tag_filter", filter)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return fmt.Errorf("condition of group %d changed concurrently; retry startup", row.ID)
		}
	}
	return nil
}
