// Ported from github.com/kiss-kedaya/chanshui (MIT License).
// Copyright (c) 2026 Chanshui contributors.
// See LICENSE in this directory for the full license text.

package intelligenceiq

// VisionChartV2Tag marks v2 20-bar integer-grid direct close-price sum charts.
const VisionChartV2Tag = "版式:v2-20bar-sum"

func hasTag(tags []string, target string) bool {
	for _, tag := range tags {
		if tag == target {
			return true
		}
	}
	return false
}
