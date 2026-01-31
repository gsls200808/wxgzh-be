package schedule

import (
	"github.com/robfig/cron/v3"
	"log"
	"sync"
)

/**
 * Created by Goland
 * User: wkk alisleepy@hotmail.com
 * Time: 2023/1/8 - 02:02
 * Desc: <统一定时任务管理>
 */

// Conrs 定时器
var Conrs *cron.Cron

// 控制并发任务数量的通道
var taskQueue chan struct{}

// WaitGroup 用于等待所有任务完成
var wg sync.WaitGroup

// HandleCorn 定时任务入口
func init() {
	// 创建一个缓冲通道，限制并发任务数量为2
	taskQueue = make(chan struct{}, 2)

	//dump.P("开始处理定时任务")
	Conrs = cron.New() // 定时任务
	Conrs.Start()

	// 每10分钟同步木头线报到远程
	/*_, err206 := Conrs.AddFunc("@every 10h", func() {
		runTask(client.AAAService)
	})
	if err206 != nil {
		log.Println("处理 AAAService 定时任务失败。。。")
		return
	}
	*/

}

// runTask 用于控制并发任务数量
func runTask(task func() error) {
	// 将任务添加到队列中
	taskQueue <- struct{}{}
	wg.Add(1)

	go func() {
		defer wg.Done()
		defer func() {
			// 任务完成后释放队列空间
			<-taskQueue
		}()

		err := task()
		if err != nil {
			log.Printf("任务执行失败: %v\n", err)
		}
	}()
}

// 确保所有任务在程序退出前完成
func Wait() {
	wg.Wait()
}
