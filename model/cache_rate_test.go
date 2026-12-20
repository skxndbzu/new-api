package model

import (
	"os"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestCacheUsageForLogPreservesProtocolSemantics(t *testing.T) {
	for _, tc := range []struct {
		name               string
		prompt             int
		fields             map[string]any
		input, read, write int
	}{
		{"openai", 100000, map[string]any{"cache_tokens": 71000}, 100000, 71000, 0},
		{"claude", 20000, map[string]any{"claude": true, "cache_tokens": 60000, "cache_creation_tokens": 20000}, 100000, 60000, 20000},
		{"openrouter claude", 20000, map[string]any{"usage_semantic": "anthropic", "cache_tokens": 60000, "cache_creation_tokens": 20000}, 100000, 60000, 20000},
		{"explicit total takes precedence", 100000, map[string]any{"claude": true, "input_tokens_total": 100000, "cache_tokens": 90000}, 100000, 90000, 0},
		{"split writes counted once", 20000, map[string]any{"claude": true, "cache_tokens": 60000, "cache_creation_tokens": 20000, "cache_creation_tokens_5m": 15000, "cache_creation_tokens_1h": 5000, "cache_write_tokens": 20000}, 100000, 60000, 20000},
		{"all cached claude", 0, map[string]any{"claude": true, "cache_tokens": 100000}, 100000, 100000, 0},
		{"negative usage", -10, map[string]any{"cache_tokens": -1, "cache_creation_tokens": -2}, 0, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			other := NewLogOther()
			other.MergePublic(tc.fields)
			before := other.JSONString()
			input, read, write := cacheUsageForLog(tc.prompt, other)
			assert.Equal(t, tc.input, input)
			assert.Equal(t, tc.read, read)
			assert.Equal(t, tc.write, write)
			assert.Equal(t, before, other.JSONString(), "analytics must not mutate billing metadata")
		})
	}
}

// Exact pre-upgrade quota_data columns and indexes from the deployed checkout.
type quotaDataBeforeCacheRates struct {
	Id        int    `json:"id"`
	UserID    int    `gorm:"index"`
	Username  string `gorm:"index:idx_qdt_model_user_name,priority:2;size:64;default:''"`
	ModelName string `gorm:"index:idx_qdt_model_user_name,priority:1;size:64;default:''"`
	CreatedAt int64  `gorm:"bigint;index:idx_qdt_created_at,priority:2"`
	UseGroup  string `gorm:"index;size:64;default:''"`
	TokenID   int    `gorm:"index;default:0"`
	ChannelID int    `gorm:"index;default:0"`
	NodeName  string `gorm:"index;size:64;default:''"`
	TokenUsed int    `gorm:"default:0"`
	Count     int    `gorm:"default:0"`
	Quota     int    `gorm:"default:0"`
}

func (quotaDataBeforeCacheRates) TableName() string { return "quota_data" }

func TestCacheRateDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			var driver gorm.Dialector
			switch dialect {
			case "sqlite":
				driver = sqlite.Open(":memory:")
			case "mysql":
				dsn := os.Getenv("TEST_MYSQL_DSN")
				if dsn == "" {
					t.Skip("TEST_MYSQL_DSN is not configured")
				}
				driver = mysql.Open(dsn)
			case "postgres":
				dsn := os.Getenv("TEST_POSTGRES_DSN")
				if dsn == "" {
					t.Skip("TEST_POSTGRES_DSN is not configured")
				}
				driver = postgres.Open(dsn)
			}
			db, err := gorm.Open(driver, &gorm.Config{})
			require.NoError(t, err)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			sqlDB.SetMaxOpenConns(1)
			oldDB, oldMemory := DB, common.MemoryCacheEnabled
			DB, common.MemoryCacheEnabled = db, false
			t.Cleanup(func() { DB, common.MemoryCacheEnabled = oldDB, oldMemory; assert.NoError(t, sqlDB.Close()) })
			versionSQL := "SELECT version()"
			if dialect == "sqlite" {
				versionSQL = "SELECT sqlite_version()"
			}
			var version string
			require.NoError(t, db.Raw(versionSQL).Scan(&version).Error)
			t.Logf("database version: %s", version)
			for _, upgrade := range []bool{false, true} {
				name := "fresh"
				if upgrade {
					name = "upgrade"
				}
				t.Run(name, func(t *testing.T) {
					require.NoError(t, db.Migrator().DropTable(&QuotaData{}))
					require.NoError(t, db.Exec("CREATE TABLE IF NOT EXISTS channels (id integer PRIMARY KEY, name varchar(64))").Error)
					require.NoError(t, db.Exec("DELETE FROM channels").Error)
					require.NoError(t, db.Exec("INSERT INTO channels (id, name) VALUES (12, 'primary')").Error)
					if upgrade {
						require.NoError(t, db.AutoMigrate(&quotaDataBeforeCacheRates{}))
						require.NoError(t, db.Create(&quotaDataBeforeCacheRates{UserID: 1, Username: "alice", ModelName: "gpt", CreatedAt: 3600, UseGroup: "vip", ChannelID: 12, Count: 5, Quota: 700, TokenUsed: 10000}).Error)
					}
					require.NoError(t, db.AutoMigrate(&QuotaData{}))
					require.NoError(t, db.AutoMigrate(&QuotaData{}))
					assert.True(t, db.Migrator().HasIndex(&QuotaData{}, "idx_qdt_model_user_name"))
					assert.True(t, db.Migrator().HasIndex(&QuotaData{}, "idx_qdt_created_at"))
					CacheQuotaData = make(map[string]*QuotaData)
					for _, p := range []QuotaDataLogParams{
						{UserID: 1, Username: "alice", ModelName: "gpt", CreatedAt: 3660, UseGroup: "vip", ChannelID: 12, PromptTokens: 100, CacheReadTokens: 90, Quota: 10, TokenUsed: 105},
						{UserID: 1, Username: "alice", ModelName: "gpt", CreatedAt: 3670, UseGroup: "vip", ChannelID: 12, PromptTokens: 900, CacheReadTokens: 450, CacheCreationTokens: 90, Quota: 20, TokenUsed: 905},
					} {
						LogQuotaData(p)
					}
					SaveQuotaDataCache()
					LogQuotaData(QuotaDataLogParams{UserID: 2, Username: "bob", ModelName: "gpt", CreatedAt: 3660, UseGroup: "default", ChannelID: 12, PromptTokens: 100, Quota: 30, TokenUsed: 110})
					SaveQuotaDataCache()
					self, err := GetQuotaDataByUserId(1, 3600, 7200)
					require.NoError(t, err)
					require.Len(t, self, 1)
					assert.Equal(t, 1000, self[0].PromptTokens)
					assert.Equal(t, int64(540), self[0].CacheReadTokens)
					assert.Equal(t, int64(90), self[0].CacheCreationTokens)
					assert.Equal(t, 2, self[0].CacheHitCount)
					assert.Equal(t, 2, self[0].CacheStatsCount, "old requests must not dilute the hit rate")
					wantQuota, wantCount := 30, 2
					if upgrade {
						wantQuota += 700
						wantCount += 5
					}
					assert.Equal(t, wantQuota, self[0].Quota)
					assert.Equal(t, wantCount, self[0].Count)
					models, err := GetAllQuotaDates(3600, 7200, "")
					require.NoError(t, err)
					require.Len(t, models, 1)
					assert.Equal(t, 1100, models[0].PromptTokens)
					assert.Equal(t, 3, models[0].CacheStatsCount)
					users, err := GetQuotaDataGroupByUser(3600, 7200, "bob")
					require.NoError(t, err)
					require.Len(t, users, 1)
					assert.Zero(t, users[0].CacheReadTokens)
					groups, err := GetQuotaDataGroupByGroup(3600, 7200, "", 1)
					require.NoError(t, err)
					require.Len(t, groups, 1)
					assert.Equal(t, "vip", groups[0].UseGroup)
					channels, err := GetQuotaDataGroupByChannel(3600, 7200, "alice")
					require.NoError(t, err)
					require.Len(t, channels, 1)
					assert.Equal(t, "primary", channels[0].ChannelName)
					assert.Equal(t, 1000, channels[0].PromptTokens)
					outside, err := GetAllQuotaDates(7201, 8000, "")
					require.NoError(t, err)
					assert.Empty(t, outside)
				})
			}
			require.NoError(t, db.Migrator().DropTable(&QuotaData{}))
			require.NoError(t, db.Exec("DROP TABLE channels").Error)
		})
	}
}
