package routes

import (
	"gin-epg/internal/app/controller"
	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	"time"
)

func SetRouter() *gin.Engine {
	r := gin.Default()

	// 配置 CORS 中间件
	r.Use(cors.New(cors.Config{
		AllowOrigins:     []string{"*"}, // 允许所有来源
		AllowMethods:     []string{"GET", "POST", "PUT", "DELETE", "OPTIONS"},
		AllowHeaders:     []string{"Origin", "Content-Length", "Content-Type", "Authorization", "token"},
		ExposeHeaders:    []string{"Content-Length"},
		AllowCredentials: true,
		MaxAge:           12 * time.Hour,
	}))

	toolGroup := r.Group("tool")
	{
		toolGroup.GET("/cron", controller.Cron)
	}

	// 微信公众号路由
	wechatGroup := r.Group("wechat")
	{
		wechatGroup.Any("", controller.WechatHandler)
	}

	return r
}
