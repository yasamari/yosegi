package recording

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sync"
)

// channels.json is derived from SlashNephy/kotatsu (originally SlashNephy/saya-definitions,
// MIT License; see channels.LICENSE):
// https://github.com/SlashNephy/kotatsu/blob/1f0837382d6a17cb2e2c928715f535bf920ca97e/backend/internal/infra/animedata/channels.json
//
//go:embed channels.json
var channelsJSON []byte

type channelFile struct {
	Channels []channelEntry `json:"channels"`
}

type channelEntry struct {
	Name       string `json:"name"`
	Type       string `json:"type"`
	ServiceIDs []int  `json:"serviceIds"`
	NetworkID  int    `json:"networkId"`
	SyobocalID *int   `json:"syobocalId"`
	NicojkID   *int   `json:"nicojkId"`
}

// ChannelDB resolves (OriginalNetworkID, ServiceID) pairs from EDCB .program.txt files
// into Niconico Jikkyo IDs (e.g. "jk141", "jk211", "jk1").
type ChannelDB struct {
	terrestrialBySID map[int]string
	nonTerrByNIDSID  map[[2]int]string
}

var (
	defaultDBOnce sync.Once
	defaultDB     *ChannelDB
)

func DefaultChannelDB() *ChannelDB {
	defaultDBOnce.Do(func() {
		defaultDB = loadEmbeddedChannelDB()
	})
	return defaultDB
}

func loadEmbeddedChannelDB() *ChannelDB {
	db := &ChannelDB{
		terrestrialBySID: make(map[int]string),
		nonTerrByNIDSID:  make(map[[2]int]string),
	}

	var parsed channelFile
	if err := json.Unmarshal(channelsJSON, &parsed); err == nil {
		for _, ch := range parsed.Channels {
			if ch.NicojkID == nil || *ch.NicojkID <= 0 {
				continue
			}
			jk := fmt.Sprintf("jk%d", *ch.NicojkID)
			if ch.NetworkID == 15 {
				for _, sid := range ch.ServiceIDs {
					db.terrestrialBySID[sid] = jk
				}
			} else {
				for _, sid := range ch.ServiceIDs {
					db.nonTerrByNIDSID[[2]int{ch.NetworkID, sid}] = jk
				}
			}
		}
	}

	// Supplements for NX-Jikkyo / newer channels where kotatsu's channels.json has null or legacy entries.
	// Terrestrial (NetworkID 15)
	db.terrestrialBySID[43056] = "jk13" // サンテレビ
	db.terrestrialBySID[42032] = "jk14" // KBS京都
	// BS (NetworkID 4)
	db.nonTerrByNIDSID[[2]int{4, 101}] = "jk101" // NHK BS
	db.nonTerrByNIDSID[[2]int{4, 102}] = "jk101"
	db.nonTerrByNIDSID[[2]int{4, 200}] = "jk200" // BS10
	db.nonTerrByNIDSID[[2]int{4, 201}] = "jk201" // BS10スターチャンネル
	db.nonTerrByNIDSID[[2]int{4, 260}] = "jk260" // J:COM BS / BS松竹東急
	// CS (AT-X uses NID 6 or 7 depending on broadcaster/tuner)
	db.nonTerrByNIDSID[[2]int{6, 333}] = "jk333"
	db.nonTerrByNIDSID[[2]int{7, 333}] = "jk333"

	return db
}

// ResolveJikkyoID resolves an ARIB (OriginalNetworkID, ServiceID) pair to a Jikkyo ID.
func (db *ChannelDB) ResolveJikkyoID(networkID, serviceID int) (string, bool) {
	if db == nil || serviceID <= 0 {
		return "", false
	}
	// Terrestrial NIDs lie in 0x7880..0x7fef (or 15 in normalized tables).
	if networkID == 15 || (networkID >= 0x7880 && networkID <= 0x7fef) {
		// Check primary service ID and up to 2 subchannel offsets, matching KonomiTV's JikkyoClient.
		for delta := 0; delta <= 2; delta++ {
			if jk, ok := db.terrestrialBySID[serviceID-delta]; ok {
				return jk, true
			}
		}
		return "", false
	}
	if jk, ok := db.nonTerrByNIDSID[[2]int{networkID, serviceID}]; ok {
		return jk, true
	}
	return "", false
}
