package model

import (
	"errors"
	"math"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"

	"github.com/bytedance/gopkg/util/gopool"
	"gorm.io/gorm"
)

const (
	BatchUpdateTypeUserQuota = iota
	BatchUpdateTypeTokenQuota
	BatchUpdateTypeUsedQuota
	BatchUpdateTypeChannelUsedQuota
	BatchUpdateTypeRequestCount
	BatchUpdateTypeCount // if you add a new type, you need to add a new map and a new lock
)

var batchUpdateStores []map[int]int
var walletBatchMembers = make(map[int][]WalletBatchMember)
var batchUpdateLocks []sync.Mutex
var batchFlushLock sync.Mutex
var pendingWalletBatches []userWalletBatch

type userWalletBatch struct {
	stamp                                  string
	userID, quota, usedQuota, requestCount int
	members                                []WalletBatchMember
}

func init() {
	for range BatchUpdateTypeCount {
		batchUpdateStores = append(batchUpdateStores, make(map[int]int))
		batchUpdateLocks = append(batchUpdateLocks, sync.Mutex{})
	}
}

func InitBatchUpdater() {
	gopool.Go(func() {
		for {
			time.Sleep(time.Duration(common.BatchUpdateInterval) * time.Second)
			batchUpdate()
		}
	})
}

func addNewRecord(type_ int, id int, value int, reference ...string) {
	batchUpdateLocks[type_].Lock()
	defer batchUpdateLocks[type_].Unlock()
	if type_ == BatchUpdateTypeUserQuota && value != 0 {
		walletBatchMembers[id] = append(walletBatchMembers[id], WalletBatchMember{UserID: id, Reference: walletSource("unlinked", reference), Delta: int64(value), RecordedAt: time.Now().Unix()})
	}
	old, ok := batchUpdateStores[type_][id]
	if !ok {
		batchUpdateStores[type_][id] = value
		return
	}

	sum := old + value
	if (value > 0 && sum < old) || (value < 0 && sum > old) {
		common.SysError(common.LogText("batch update overflow: type=%d id=%d old=%d value=%d", type_, id, old, value))
		if value > 0 {
			sum = math.MaxInt
		} else {
			sum = math.MinInt
		}
	}
	batchUpdateStores[type_][id] = sum
}

func batchUpdate() {
	batchFlushLock.Lock()
	defer batchFlushLock.Unlock()
	// check if there's any data to update
	hasData := false
	for i := range BatchUpdateTypeCount {
		batchUpdateLocks[i].Lock()
		if len(batchUpdateStores[i]) > 0 {
			hasData = true
			batchUpdateLocks[i].Unlock()
			break
		}
		batchUpdateLocks[i].Unlock()
	}

	if !hasData && len(pendingWalletBatches) == 0 {
		return
	}

	common.SysLog(common.LogText("batch update started"))
	var members map[int][]WalletBatchMember
	stores := make([]map[int]int, BatchUpdateTypeCount)
	for i := range BatchUpdateTypeCount {
		batchUpdateLocks[i].Lock()
		if i == BatchUpdateTypeUserQuota {
			members = walletBatchMembers
			walletBatchMembers = make(map[int][]WalletBatchMember)
		}
		stores[i] = batchUpdateStores[i]
		batchUpdateStores[i] = make(map[int]int)
		batchUpdateLocks[i].Unlock()
	}

	for i, store := range stores {
		if i == BatchUpdateTypeUserQuota || i == BatchUpdateTypeUsedQuota || i == BatchUpdateTypeRequestCount {
			continue
		}
		for key, value := range store {
			switch i {
			case BatchUpdateTypeTokenQuota:
				err := increaseTokenQuota(key, value)
				if err != nil {
					common.SysLog(common.LogText("failed to batch update token quota: %s", err.Error()))
				}
			case BatchUpdateTypeChannelUsedQuota:
				updateChannelUsedQuota(key, value)
			}
		}
	}

	userQuotaStore := stores[BatchUpdateTypeUserQuota]
	usedQuotaStore := stores[BatchUpdateTypeUsedQuota]
	requestCountStore := stores[BatchUpdateTypeRequestCount]

	userIDs := make(map[int]struct{}, len(userQuotaStore)+len(usedQuotaStore)+len(requestCountStore))
	for key := range userQuotaStore {
		userIDs[key] = struct{}{}
	}
	for key := range usedQuotaStore {
		userIDs[key] = struct{}{}
	}
	for key := range requestCountStore {
		userIDs[key] = struct{}{}
	}
	for key := range userIDs {
		pendingWalletBatches = append(pendingWalletBatches, userWalletBatch{
			stamp: walletStamp("relay_batch"), userID: key, quota: userQuotaStore[key],
			usedQuota: usedQuotaStore[key], requestCount: requestCountStore[key], members: members[key],
		})
	}
	failed := pendingWalletBatches[:0]
	blockedUsers := make(map[int]bool)
	for _, batch := range pendingWalletBatches {
		if !blockedUsers[batch.userID] {
			if err := batch.apply(DB); err == nil {
				continue
			} else {
				common.SysLog(common.LogText("failed to batch update user quota, used quota and request count: %s", err.Error()))
			}
			blockedUsers[batch.userID] = true
		}
		failed = append(failed, batch)
	}
	clear(pendingWalletBatches[len(failed):])
	pendingWalletBatches = failed
	common.SysLog(common.LogText("batch update finished"))
}

func RecordExist(err error) (bool, error) {
	if err == nil {
		return true, nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	return false, err
}

func shouldUpdateRedis(fromDB bool, err error) bool {
	return common.RedisEnabled && fromDB && err == nil
}
