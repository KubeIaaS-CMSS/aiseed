// Package all blank-imports every provider driver so their init() registration
// runs. Import this once from the app assembly.
package all

import (
	_ "aiseed.ai/aiseed/internal/server/provider/aliyun"
	_ "aiseed.ai/aiseed/internal/server/provider/autodl"
	_ "aiseed.ai/aiseed/internal/server/provider/compshare"
	_ "aiseed.ai/aiseed/internal/server/provider/digitalocean"
	_ "aiseed.ai/aiseed/internal/server/provider/runpod"
	_ "aiseed.ai/aiseed/internal/server/provider/vast"
	_ "aiseed.ai/aiseed/internal/server/provider/zstack/cloud"
)
