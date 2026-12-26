package devices

// ProtocolVersion is the peer protocol version spoken by this build.
const ProtocolVersion = 1

// Feature names advertised by /v1/peer/status (spec 95 REQ-MDV-021, API-MDV-044).
const (
	FeatureWorkbench     = "workbench"
	FeatureChats         = "chats"
	FeatureTools         = "tools"
	FeatureKnowledge     = "knowledge"
	FeatureRouterCopy    = "router_copy"
	FeatureMemorySync    = "memory_sync"   // spec 97
	FeatureOrchestration = "orchestration" // spec 99
)

// LocalFeatures returns the ordered list of features supported by this build.
func LocalFeatures() []string {
	return []string{
		FeatureWorkbench,
		FeatureChats,
		FeatureTools,
		FeatureKnowledge,
		FeatureRouterCopy,
		FeatureMemorySync,
		FeatureOrchestration,
	}
}

// Missing returns the features present in self that peer does not advertise.
func Missing(self, peer []string) []string {
	have := make(map[string]struct{}, len(peer))
	for _, f := range peer {
		have[f] = struct{}{}
	}
	missing := make([]string, 0)
	for _, f := range self {
		if _, ok := have[f]; !ok {
			missing = append(missing, f)
		}
	}
	return missing
}

// HasFeature reports whether features contains target.
func HasFeature(features []string, target string) bool {
	for _, f := range features {
		if f == target {
			return true
		}
	}
	return false
}
