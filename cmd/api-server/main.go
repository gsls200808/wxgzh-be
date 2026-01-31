// main.go
package main

import (
	"fmt"
	"gin-epg/internal/app/common/util"
	"github.com/google/uuid" // 添加 UUID 包导入

	"gin-epg/internal/app/client"
	"gin-epg/internal/app/dao"
	"gin-epg/internal/app/routes"
	"gin-epg/internal/app/schedule"
	_ "github.com/jinzhu/gorm/dialects/mysql"
	"log"
)

func main() {
	// 初始化定时器服务
	defer schedule.Conrs.Stop()

	// 初始化日志服务
	err := dao.InitLogger()
	if err != nil {
		log.Fatalf("初始化日志服务失败: %v", err)
	} else {
		fmt.Println("初始化日志服务成功")
	}

	// 从配置文件中提取 mqtt.device 列表
	deviceList, err := util.GetGenericList("mqtt.device")
	if err != nil {
		log.Fatalf("加载设备列表失败: %v", err)
	}

	// 遍历列表并处理每个 map 对象
	deviceMacMap := make(map[string]string)
	for _, device := range deviceList {
		deviceName, nameOk := device["deviceName"].(string)
		deviceId, idOk := device["deviceId"].(string)

		if nameOk && idOk {
			deviceMacMap[deviceName] = deviceId
		}
	}
	fmt.Println("设备列表加载成功:", deviceMacMap)

	// 从配置文件中读取 MQTT broker 地址
	brokerAddr, err := util.GetConfigValueAsString("mqtt.broker")
	if err != nil {
		log.Fatalf("获取 MQTT broker 地址失败: %v", err)
	}

	// 初始化MQTT短信客户端
	clientID := fmt.Sprintf("sms-gateway-client-%s", uuid.New().String()) // 生成带UUID的客户端ID

	// 初始化MQTT短信客户端
	err2 := client.InitMqttSmsClient(
		brokerAddr,   // 使用从配置文件读取的 broker 地址
		clientID,     // 客户端ID
		deviceMacMap, // 设备名到MAC地址的映射
	)
	if err2 != nil {
		log.Fatalf("初始化MQTT短信客户端失败: %v", err2)
	}
	defer client.CloseMqttSmsClient()

	r := routes.SetRouter()
	r.Run(":8086")
}
