package orchestration

import "fmt"

// Task snapshots omit private account references. Rebind only a unique account
// on the original device. A missing or ambiguous label must never select Auto.
// An account that Lana picked by itself is not bound: every try may use another.
func restoreLaunchAccount(node *PlanNode, item ChoiceCatalogItem, localID string) error {
	if node.AccountAuto {
		node.AccountRef = ""
		return nil
	}
	if node.AccountRef != "" || node.AccountLabel == "" {
		return nil
	}
	var ref string
	for _, account := range item.Accounts {
		if account.Label != node.AccountLabel || (account.DeviceID != "" && account.DeviceID != localID) {
			continue
		}
		if ref != "" {
			return fmt.Errorf("%s has multiple accounts with this label. Choose the account again", item.Name)
		}
		ref = account.Ref
	}
	if ref == "" || (node.DeviceID != "" && node.DeviceID != localID) {
		return fmt.Errorf("%s cannot use the saved account on this device. Choose an account on the target device", item.Name)
	}
	node.AccountRef = ref
	return nil
}

func executionRole(node PlanNode) string {
	if node.Kind == "review" || node.Kind == "check" {
		return RoleReviewer
	}
	if node.Role == "" {
		return RoleWorker
	}
	return node.Role
}
