package client

import (
	"fmt"
	"log"
	"sync"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

// 新增：请求状态枚举，管理短信指令的处理状态
type SmsRequestStatus string

const (
	StatusProcessing SmsRequestStatus = "processing" // 处理中（首次请求已发MQTT，等待响应）
	StatusSuccess    SmsRequestStatus = "success"    // 成功收到设备响应
	StatusFailed     SmsRequestStatus = "failed"     // MQTT发送失败
	StatusTimeout    SmsRequestStatus = "timeout"    // 14秒超时未收到响应
)

// 新增：单个短信请求的状态信息 - 核心修改：添加同步通道、最终结果字段
type SmsRequestInfo struct {
	Status      SmsRequestStatus // 请求状态
	Result      string           // 响应结果/错误信息（状态记录用）
	Expire      time.Time        // 状态过期时间（避免内存泄漏，默认5分钟后清理）
	Device      string           // 设备名称
	UpTopic     string           // 设备上行主题（监听响应用）
	ResultChan  chan struct{}    // 同步等待通道：关闭时表示有最终结果，唤醒所有挂起请求
	FinalResult string           // 最终结果：供所有同MsgId请求统一返回
	FinalErr    error            // 最终错误：供所有同MsgId请求统一返回
}

// MqttSmsClient MQTT短信客户端结构
type MqttSmsClient struct {
	Client       mqtt.Client
	DeviceTopics map[string]*DeviceTopicConfig // 设备主题配置，key为设备名
	DeviceMacMap map[string]string             // 设备名到MAC地址的映射
	SmsResults   map[string]string             // 存储设备原始响应，key为上行主题
	Broker       string                        // 保存broker地址
	ClientID     string                        // 保存clientID
	mutex        sync.RWMutex                  // 保护并发访问
	SmsRequests  map[string]*SmsRequestInfo    // 短信请求状态管理，key为微信MsgId（唯一幂等键）
}

// DeviceTopicConfig 设备主题配置
type DeviceTopicConfig struct {
	UpTopic   string // 上行主题：设备→服务（接收短信响应）
	DownTopic string // 下行主题：服务→设备（发送短信指令）
}

// 全局MQTT短信客户端实例
var SmsClient *MqttSmsClient

// ConnectionLostHandler 连接丢失处理函数
var ConnectionLostHandler mqtt.ConnectionLostHandler = func(client mqtt.Client, err error) {
	log.Printf("MQTT连接丢失: %v, 正在尝试重连...", err)

	// 断开当前连接
	if client.IsConnected() {
		client.Disconnect(250)
	}

	// 重新初始化客户端
	for {
		time.Sleep(5 * time.Second) // 等待5秒后重试

		// 重新初始化MQTT客户端
		newClient, err := SmsClient.reconnectMqttClient()
		if err != nil {
			log.Printf("重连失败: %v", err)
			continue
		}

		// 替换全局客户端实例
		SmsClient.Client = newClient

		log.Println("MQTT客户端重连成功")

		// 重新订阅所有主题
		if err := resubscribeAllTopics(); err != nil {
			log.Printf("重连后重新订阅主题失败: %v", err)
			continue
		}

		break // 成功重连并订阅后退出循环
	}
}

// reconnectMqttClient 重新连接MQTT客户端
func (m *MqttSmsClient) reconnectMqttClient() (mqtt.Client, error) {
	if m == nil {
		return nil, fmt.Errorf("SMS客户端未初始化")
	}

	opts := mqtt.NewClientOptions()
	opts.AddBroker(m.Broker)
	opts.SetClientID(m.ClientID + "-reconnect-" + time.Now().Format("20060102150405"))
	opts.SetUsername("")
	opts.SetPassword("")
	opts.SetCleanSession(true)
	opts.SetKeepAlive(60)
	opts.SetAutoReconnect(false) // 手动控制重连
	opts.SetOnConnectHandler(connectHandler)

	client := mqtt.NewClient(opts)
	token := client.Connect()

	if token.Wait() && token.Error() != nil {
		return nil, fmt.Errorf("MQTT重连失败: %v", token.Error())
	}

	return client, nil
}

// connectHandler 连接成功的回调函数
var connectHandler mqtt.OnConnectHandler = func(client mqtt.Client) {
	log.Println("MQTT客户端已连接")
}

// resubscribeAllTopics 重新订阅所有主题
func resubscribeAllTopics() error {
	if SmsClient == nil {
		return fmt.Errorf("SMS客户端未初始化")
	}

	// 新增：清理过期的请求状态（避免内存泄漏）
	SmsClient.cleanExpiredRequests()

	for deviceName, deviceConfig := range SmsClient.DeviceTopics {
		upTopic := deviceConfig.UpTopic

		token := SmsClient.Client.Subscribe(upTopic, 0, func(client mqtt.Client, msg mqtt.Message) {
			payload := string(msg.Payload())
			log.Printf("收到下行消息: %s, 主题: %s", payload, msg.Topic())

			// 将消息存储到结果映射中
			SmsClient.mutex.Lock()
			defer SmsClient.mutex.Unlock()
			SmsClient.SmsResults[msg.Topic()] = payload
		})

		if token.Wait() && token.Error() != nil {
			return fmt.Errorf("重新订阅主题 %s 失败: %v", upTopic, token.Error())
		}

		log.Printf("设备 %s 重新订阅上行主题成功 - 主题: %s", deviceName, upTopic)
	}

	log.Printf("所有主题重新订阅完成，共 %d 个设备", len(SmsClient.DeviceTopics))
	return nil
}

// InitMqttSmsClient 初始化MQTT短信客户端
func InitMqttSmsClient(broker, clientID string, deviceMacMap map[string]string) error {
	opts := mqtt.NewClientOptions()
	opts.AddBroker(broker)
	opts.SetClientID(clientID)
	opts.SetUsername("")
	opts.SetPassword("")
	opts.SetCleanSession(true)
	opts.SetKeepAlive(60)
	opts.SetAutoReconnect(false) // 禁用自动重连，使用手动重连逻辑
	opts.SetOnConnectHandler(connectHandler)
	opts.SetConnectionLostHandler(ConnectionLostHandler)

	client := mqtt.NewClient(opts)
	token := client.Connect()

	// 初始连接失败时的重试逻辑
	if token.Wait() && token.Error() != nil {
		log.Printf("MQTT初始连接失败: %v, 尝试重连...", token.Error())

		// 实现指数退避重试
		for i := 1; i <= 5; i++ {
			backoff := time.Duration(i) * time.Second
			log.Printf("第 %d 次重连尝试，等待 %v 秒...", i, backoff)

			time.Sleep(backoff)

			token = client.Connect()
			if token.Wait() && token.Error() == nil {
				log.Println("重连成功")
				break
			} else {
				log.Printf("第 %d 次重连失败: %v", i, token.Error())

				if i == 5 { // 最后一次尝试也失败了
					return fmt.Errorf("MQTT连接失败，已尝试重连5次: %v", token.Error())
				}
			}
		}
	}

	SmsClient = &MqttSmsClient{
		Client:       client,
		DeviceTopics: make(map[string]*DeviceTopicConfig),
		DeviceMacMap: deviceMacMap, // 设置设备名到MAC地址的映射
		SmsResults:   make(map[string]string),
		Broker:       broker,                           // 保存broker地址
		ClientID:     clientID,                         // 保存clientID
		SmsRequests:  make(map[string]*SmsRequestInfo), // 初始化请求状态映射
	}

	// 为每个设备创建主题配置并订阅
	for deviceName, macAddress := range deviceMacMap {
		upTopic := fmt.Sprintf("sms/%s/up", macAddress)
		downTopic := fmt.Sprintf("sms/%s/down", macAddress)

		deviceConfig := &DeviceTopicConfig{
			UpTopic:   upTopic,
			DownTopic: downTopic,
		}
		SmsClient.DeviceTopics[deviceName] = deviceConfig

		// 订阅下行主题
		token = client.Subscribe(upTopic, 0, func(client mqtt.Client, msg mqtt.Message) {
			payload := string(msg.Payload())
			log.Printf("收到上行消息: %s, 主题: %s", payload, msg.Topic())

			// 将消息存储到结果映射中
			SmsClient.mutex.Lock()
			defer SmsClient.mutex.Unlock()
			SmsClient.SmsResults[msg.Topic()] = payload
		})

		if token.Wait() && token.Error() != nil {
			return fmt.Errorf("订阅下行主题失败: %v", token.Error())
		}

		log.Printf("设备 %s 的主题配置完成 - 上行: %s, 下行: %s，已订阅上行主题", deviceName, upTopic, downTopic)
	}

	// 启动定时清理过期请求的协程（每1分钟清理一次）
	go func() {
		ticker := time.NewTicker(1 * time.Minute)
		defer ticker.Stop()
		for range ticker.C {
			SmsClient.cleanExpiredRequests()
		}
	}()

	log.Printf("MQTT短信客户端初始化成功，共配置 %d 个设备", len(deviceMacMap))
	return nil
}

// 新增：清理过期的短信请求状态（默认5分钟过期）- 新增通道关闭兜底
func (m *MqttSmsClient) cleanExpiredRequests() {
	m.mutex.Lock()
	defer m.mutex.Unlock()

	now := time.Now()
	for msgId, req := range m.SmsRequests {
		if now.After(req.Expire) {
			// 兜底：如果通道未关闭，先关闭再删除，避免协程挂起泄漏
			select {
			case <-req.ResultChan:
				// 通道已关闭，无需处理
			default:
				close(req.ResultChan)
				log.Printf("清理过期请求前关闭未关闭的通道，MsgId: %s", msgId)
			}
			// 删除过期请求
			delete(m.SmsRequests, msgId)
			log.Printf("清理过期短信请求，MsgId: %s", msgId)
		}
	}
}

// 新增：更新短信请求状态
func (m *MqttSmsClient) UpdateSmsRequestStatus(msgId string, status SmsRequestStatus, result string) {
	m.mutex.Lock()
	defer m.mutex.Unlock()

	if req, exists := m.SmsRequests[msgId]; exists {
		req.Status = status
		req.Result = result
		// 状态更新后，延长过期时间（再续5分钟）
		req.Expire = time.Now().Add(5 * time.Minute)
		log.Printf("更新短信请求状态，MsgId: %s, 状态: %s, 结果: %s", msgId, status, result)
	}
}

// GetDeviceTopicConfig 获取设备主题配置
func (m *MqttSmsClient) GetDeviceTopicConfig(deviceName string) (*DeviceTopicConfig, bool) {
	config, exists := m.DeviceTopics[deviceName]
	return config, exists
}

// GetMacByDeviceName 根据设备名获取MAC地址
func (m *MqttSmsClient) GetMacByDeviceName(deviceName string) (string, bool) {
	mac, exists := m.DeviceMacMap[deviceName]
	return mac, exists
}

// CloseMqttSmsClient 关闭MQTT客户端
func CloseMqttSmsClient() {
	if SmsClient != nil && SmsClient.Client != nil && SmsClient.Client.IsConnected() {
		SmsClient.Client.Disconnect(250)
		log.Println("MQTT客户端已断开连接")
	}
	SmsClient = nil // 清空全局实例
}

// 改造：SendSmsViaMqtt 新增msgId幂等键，14秒超时，所有同MsgId请求挂起等待最终结果
// msgId：微信MsgId（唯一标识，作为幂等键）
func SendSmsViaMqtt(msgId, deviceName, phone, content string) (string, error) {
	if SmsClient == nil {
		return "", fmt.Errorf("MQTT客户端未初始化")
	}

	// 1. 先清理过期请求，避免脏数据
	SmsClient.cleanExpiredRequests()

	// 2. 幂等校验：检查该MsgId是否已在处理中/已完成 - 核心修改
	SmsClient.mutex.RLock()
	req, exists := SmsClient.SmsRequests[msgId]
	SmsClient.mutex.RUnlock()

	if exists {
		// 已存在该请求：根据状态处理，Processing状态则挂起等待，其他状态直接返回最终结果
		switch req.Status {
		case StatusProcessing:
			log.Printf("MsgId: %s 存在重试请求，挂起等待最终结果", msgId)
			// 挂起等待：通道关闭则表示有最终结果，无需判断通道内容
			<-req.ResultChan
			// 通道关闭后，直接返回最终结果/错误
			return req.FinalResult, req.FinalErr
		case StatusSuccess, StatusFailed, StatusTimeout:
			// 非处理中状态，直接返回最终结果
			return req.FinalResult, req.FinalErr
		default:
			return "指令状态未知", fmt.Errorf("未知的请求状态：%s", req.Status)
		}
	}

	// 3. 获取设备配置，校验设备是否存在
	deviceConfig, exists := SmsClient.GetDeviceTopicConfig(deviceName)
	if !exists {
		errMsg := fmt.Sprintf("设备 %s 未配置", deviceName)
		return "", fmt.Errorf(errMsg)
	}

	// 4. 初始化请求状态：标记为处理中，初始化同步通道和最终结果字段 - 核心修改
	SmsClient.mutex.Lock()
	SmsClient.SmsRequests[msgId] = &SmsRequestInfo{
		Status:      StatusProcessing,
		Result:      "",
		Expire:      time.Now().Add(5 * time.Minute), // 5分钟过期，避免内存泄漏
		Device:      deviceName,
		UpTopic:     deviceConfig.UpTopic,
		ResultChan:  make(chan struct{}), // 初始化无缓冲通道，用于同步
		FinalResult: "",                  // 初始化最终结果
		FinalErr:    nil,                 // 初始化最终错误
	}
	// 解锁前重新获取req，保证后续操作的是最新实例
	req = SmsClient.SmsRequests[msgId]
	SmsClient.mutex.Unlock()
	log.Printf("初始化短信请求状态，MsgId: %s, 设备: %s，创建同步通道", msgId, deviceName)

	// 5. 构造短信发送指令（JSON格式）
	smsCommand := fmt.Sprintf(`{"command":"SEND_SMS","device":"%s","phone":"%s","content":"%s"}`, deviceName, phone, content)

	// 打印调试日志
	log.Printf("准备发送短信 - 设备: %s, MAC: %s, 主题: %s, 内容: %s, MsgId: %s",
		deviceName, SmsClient.DeviceMacMap[deviceName], deviceConfig.DownTopic, smsCommand, msgId)

	// 6. 发送MQTT到下行主题DownTopic
	token := SmsClient.Client.Publish(deviceConfig.DownTopic, 0, false, smsCommand)
	if token.Wait() && token.Error() != nil {
		errMsg := fmt.Sprintf("发送短信指令失败: %v", token.Error())
		// 更新状态为失败 + 设置最终结果 + 关闭通道唤醒所有请求 - 核心修改
		SmsClient.mutex.Lock()
		req.Status = StatusFailed
		req.Result = errMsg
		req.FinalResult = errMsg
		req.FinalErr = fmt.Errorf(errMsg)
		close(req.ResultChan) // 关闭通道，唤醒所有挂起的重试请求
		SmsClient.mutex.Unlock()
		// 同时更新原有状态管理（日志用）
		SmsClient.UpdateSmsRequestStatus(msgId, StatusFailed, errMsg)
		log.Printf(errMsg+", MsgId: %s", msgId)
		return req.FinalResult, req.FinalErr
	}

	log.Printf("短信指令已发送到设备 %s (MAC: %s): %s, MsgId: %s", deviceName,
		SmsClient.DeviceMacMap[deviceName], smsCommand, msgId)

	// 7. 监听设备响应：14秒超时，轮询间隔500ms，获取结果后设置最终值并关闭通道
	timeout := time.After(14 * time.Second)
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-timeout:
			// 超时：设置最终结果 + 关闭通道唤醒所有请求
			timeoutMsg := "等待设备响应超时（14秒），请稍后从推送通道查看结果"
			SmsClient.mutex.Lock()
			req.Status = StatusTimeout
			req.Result = timeoutMsg
			req.FinalResult = timeoutMsg
			req.FinalErr = nil
			close(req.ResultChan) // 关闭通道
			SmsClient.mutex.Unlock()
			// 更新原有状态管理
			SmsClient.UpdateSmsRequestStatus(msgId, StatusTimeout, timeoutMsg)
			return req.FinalResult, req.FinalErr
		case <-ticker.C:
			// 轮询获取设备响应
			SmsClient.mutex.RLock()
			response, exists := SmsClient.SmsResults[deviceConfig.UpTopic]
			SmsClient.mutex.RUnlock()

			if exists {
				// 收到响应：清除原始响应 + 设置最终结果 + 关闭通道唤醒所有请求
				SmsClient.mutex.Lock()
				delete(SmsClient.SmsResults, deviceConfig.UpTopic)
				req.Status = StatusSuccess
				req.Result = response
				req.FinalResult = response
				req.FinalErr = nil
				close(req.ResultChan) // 关闭通道
				SmsClient.mutex.Unlock()
				// 更新原有状态管理
				SmsClient.UpdateSmsRequestStatus(msgId, StatusSuccess, response)
				log.Printf("收到设备 %s 的响应: %s, MsgId: %s", deviceName, response, msgId)
				return req.FinalResult, req.FinalErr
			}
		}
	}
}
