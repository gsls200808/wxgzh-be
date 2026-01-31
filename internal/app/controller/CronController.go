package controller

import (
	"gin-epg/internal/app/common/rsp"
	"github.com/gin-gonic/gin"
	"io"
)

// ReadSeekCloser 适配器结构体，将 io.ReadSeeker 转换为 io.ReadCloser
type ReadSeekCloser struct {
	io.ReadSeeker
}

// Close 实现 io.Closer 接口
func (rsc *ReadSeekCloser) Close() error {
	return nil // 如果需要关闭底层资源，可以在这里实现
}

func Cron(c *gin.Context) {
	name := c.DefaultQuery("name", "")
	switch name {

	case "abc":
		rsp.Success(c, "请求成功", nil)
	case "def":
		rsp.Success(c, "请求成功", nil)
	case "ghi":
		rsp.Success(c, "请求成功", nil)
	case "jkl":
		rsp.Success(c, "请求成功", nil)
	}

	// 返回响应
	rsp.Success(c, "请求成功", nil)
}
