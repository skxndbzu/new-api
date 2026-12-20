package controller

import (
	"net/http"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func ReconciliationWallet(c *gin.Context) {
	zone := time.FixedZone("Asia/Shanghai", 8*3600)
	day := c.DefaultQuery("day", time.Now().In(zone).Format(time.DateOnly))
	_, dateErr := time.Parse(time.DateOnly, day)
	userID, userErr := strconv.Atoi(c.DefaultQuery("user_id", "0"))
	beforeID, cursorErr := strconv.ParseInt(c.DefaultQuery("before_id", "0"), 10, 64)
	if dateErr != nil || userErr != nil || cursorErr != nil || userID < 0 || beforeID < 0 {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	rows, err := model.WalletMovementsForDay(model.DB.WithContext(c.Request.Context()), day, userID, beforeID, 101)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	next := int64(0)
	if len(rows) > 100 {
		rows = rows[:100]
		next = rows[99].ID
	}
	common.ApiSuccess(c, gin.H{"rows": rows, "next_cursor": next, "day": day})
}
