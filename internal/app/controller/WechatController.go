package controller

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"gin-epg/internal/app/client"
	"gin-epg/internal/app/common/util"
	"github.com/clbanning/mxj/v2"
	"github.com/gin-gonic/gin"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

const PKCS7_BLOCK_SIZE = 32 // 全局常量：PKCS7加解填充块大小（对齐微信官方Python版）

// 微信配置：需与微信公众平台完全一致（明文模式仅需Token，兼容/安全模式需全部配置）
var (
	WechatToken          string
	WechatAppID          string
	WechatEncodingAESKey string
)

func init() {
	// 加载微信配置
	wechatConfig, err := GetWechatConfig()
	if err != nil {
		log.Fatalf("加载微信配置失败: %v", err)
	}

	WechatToken = wechatConfig["token"]
	WechatAppID = wechatConfig["appid"]
	WechatEncodingAESKey = wechatConfig["encoding_aes_key"]

	log.Printf("微信配置加载成功: Token=%s, AppID=%s", WechatToken, WechatAppID)
}

// GetWechatConfig 从配置文件中读取微信配置
func GetWechatConfig() (map[string]string, error) {
	token, err := util.GetConfigValueAsString("wechat.token")
	if err != nil {
		return nil, fmt.Errorf("获取 wechat.token 失败: %v", err)
	}

	appid, err := util.GetConfigValueAsString("wechat.appid")
	if err != nil {
		return nil, fmt.Errorf("获取 wechat.appid 失败: %v", err)
	}

	encodingAESKey, err := util.GetConfigValueAsString("wechat.encoding_aes_key")
	if err != nil {
		return nil, fmt.Errorf("获取 wechat.encoding_aes_key 失败: %v", err)
	}

	return map[string]string{
		"token":            token,
		"appid":            appid,
		"encoding_aes_key": encodingAESKey,
	}, nil
}

// WechatMsg 微信消息结构体：存储解析后的核心字段（适配个人号常用类型）
type WechatMsg struct {
	ToUserName   string // 公众号ID
	FromUserName string // 用户OpenID
	CreateTime   string // 消息创建时间戳
	MsgType      string // 消息类型：text(文本)、event(事件)
	Content      string // 文本消息内容（仅text类型有）
	Event        string // 事件类型：subscribe(关注)、unsubscribe(取消关注)（仅event类型有）
	MsgId        string // 消息唯一ID（核心：作为幂等键）
}

// WxEncryptMsg 微信加密消息结构体：兼容/安全模式下，微信推送的加密消息格式
type WxEncryptMsg struct {
	XMLName    xml.Name `xml:"xml"`
	ToUserName string   `xml:"ToUserName"`
	Encrypt    string   `xml:"Encrypt"`           // 加密后的XML消息
	AgentID    string   `xml:"AgentID,omitempty"` // 企业号用，个人号忽略
}

// WxReplyEncryptMsg 微信加密回复结构体：兼容/安全模式下，需按此格式返回加密内容
type WxReplyEncryptMsg struct {
	XMLName      xml.Name `xml:"xml"`
	Encrypt      string   `xml:"Encrypt"`      // 加密后的回复XML
	MsgSignature string   `xml:"MsgSignature"` // 消息签名
	TimeStamp    string   `xml:"TimeStamp"`    // 时间戳
	Nonce        string   `xml:"Nonce"`        // 随机数
}

// 微信官方Java版：还原4个字节的网络字节序（复刻recoverNetworkBytesOrder方法）
func recoverNetworkBytesOrder(orderBytes []byte) int {
	if len(orderBytes) != 4 {
		log.Printf("[ERROR] 微信规范：网络字节序字节数异常，期望4字节，实际%d字节", len(orderBytes))
		return 0
	}
	sourceNumber := 0
	for i := 0; i < 4; i++ {
		sourceNumber <<= 8
		sourceNumber |= int(orderBytes[i] & 0xFF) // 严格对齐Java的&0xFF操作
	}
	return sourceNumber
}

// 微信官方Java版：生成4个字节的网络字节序（复刻getNetworkBytesOrder方法，加密用）
func getNetworkBytesOrder(sourceNumber int) []byte {
	orderBytes := make([]byte, 4)
	orderBytes[3] = byte(sourceNumber & 0xFF)
	orderBytes[2] = byte((sourceNumber >> 8) & 0xFF)
	orderBytes[1] = byte((sourceNumber >> 16) & 0xFF)
	orderBytes[0] = byte((sourceNumber >> 24) & 0xFF)
	return orderBytes
}

// PKCS7Unpad 微信官方Java版PKCS7解填充（核心修改：使用PKCS7_BLOCK_SIZE=32常量，保留原有所有校验逻辑）
func PKCS7Unpad(data []byte) ([]byte, error) {
	length := len(data)
	if length == 0 {
		return nil, fmt.Errorf("PKCS7解填充：数据长度为0")
	}
	// 最后一个字节为填充长度
	padLen := int(data[length-1] & 0xFF)
	// 核心修改：校验填充长度为1~PKCS7_BLOCK_SIZE（32），替代原1~32硬编码
	if padLen < 1 || padLen > PKCS7_BLOCK_SIZE || padLen > length {
		return nil, fmt.Errorf("PKCS7解填充：填充长度异常，padLen: %d, 数据长度: %d（合法范围1~%d）", padLen, length, PKCS7_BLOCK_SIZE)
	}
	// 校验填充内容是否合法（每个填充字节都等于填充长度）
	for i := length - padLen; i < length; i++ {
		if int(data[i]&0xFF) != padLen {
			return nil, fmt.Errorf("PKCS7解填充：填充内容异常，位置%d的字节值%d不等于填充长度%d", i, data[i]&0xFF, padLen)
		}
	}
	return data[:length-padLen], nil
}

// PKCS7Pad 微信官方Java版PKCS7填充（核心修改：使用PKCS7_BLOCK_SIZE=32常量，替代原aes.BlockSize）
func PKCS7Pad(data []byte) []byte {
	if len(data) == 0 {
		log.Printf("[WARN] PKCS7填充：数据长度为0")
		return data
	}
	// 核心修改：按PKCS7_BLOCK_SIZE（32）计算填充长度，替代原aes.BlockSize
	padLen := PKCS7_BLOCK_SIZE - (len(data) % PKCS7_BLOCK_SIZE)
	pad := make([]byte, padLen)
	for i := 0; i < padLen; i++ {
		pad[i] = byte(padLen)
	}
	return append(data, pad...)
}

// WxAesDecrypt 微信官方Java版解密（完全复刻WXBizMsgCrypt.decrypt方法）
func WxAesDecrypt(encryptStr string) (string, error) {
	log.Printf("[DEBUG] 微信官方Java版解密开始，encryptStr长度: %d", len(encryptStr))
	// 1. 生成32字节AESKey：Base64_Decode(EncodingAESKey + "=")（微信官方规范）
	aesKeyBytes, err := base64.StdEncoding.DecodeString(WechatEncodingAESKey + "=")
	if err != nil {
		log.Printf("[ERROR] 微信规范：AESKey Base64解码失败, err: %v", err)
		return "", fmt.Errorf("AESKey Base64解码失败：%w", err)
	}
	if len(aesKeyBytes) != 32 {
		log.Printf("[ERROR] 微信规范：AESKey长度异常, 期望32字节, 实际%d字节", len(aesKeyBytes))
		return "", fmt.Errorf("AESKey长度异常，期望32字节，实际%d字节", len(aesKeyBytes))
	}

	// 2. 密文Base64解码（微信官方Java版：直接解码，无任何字节截取）
	encryptedBytes, err := base64.StdEncoding.DecodeString(encryptStr)
	if err != nil {
		log.Printf("[ERROR] 微信规范：密文Base64解码失败, err: %v", err)
		return "", fmt.Errorf("密文Base64解码失败：%w", err)
	}
	log.Printf("[DEBUG] 微信规范：密文Base64解码后长度: %d", len(encryptedBytes))
	if len(encryptedBytes) == 0 || len(encryptedBytes)%aes.BlockSize != 0 {
		log.Printf("[ERROR] 微信规范：密文长度异常，长度: %d", len(encryptedBytes))
		return "", fmt.Errorf("密文长度异常，不是AES块大小的倍数")
	}

	// 3. 初始化AES-CBC解密器（核心：IV是AESKey前16字节，复刻Java代码）
	block, err := aes.NewCipher(aesKeyBytes)
	if err != nil {
		log.Printf("[ERROR] 微信规范：创建AES解密器失败, err: %v", err)
		return "", fmt.Errorf("创建AES解密器失败：%w", err)
	}
	iv := aesKeyBytes[:16] // 微信官方Java版：IV = AESKey前16字节（最核心修复）
	mode := cipher.NewCBCDecrypter(block, iv)

	// 4. 解密（复刻Java：密文直接解密，无任何字节截取）
	original := make([]byte, len(encryptedBytes))
	mode.CryptBlocks(original, encryptedBytes)

	// 5. PKCS7解填充（接收解填充错误，失败直接返回）
	bytes, err := PKCS7Unpad(original)
	if err != nil {
		log.Printf("[ERROR] 微信规范：PKCS7解填充失败, err: %v", err)
		return "", fmt.Errorf("PKCS7解填充失败：%w", err)
	}
	log.Printf("[DEBUG] 微信规范：解密并PKCS7解填充后长度: %d", len(bytes))
	if len(bytes) < 20 { // 16B随机数 + 4B网络字节序，最小20字节
		log.Printf("[ERROR] 微信规范：解密后内容过短，长度: %d", len(bytes))
		return "", fmt.Errorf("解密后内容过短，最小需要20字节，实际%d字节", len(bytes))
	}

	// 6. 分离16位随机字符串、网络字节序、msg、appid（完全复刻Java代码）
	networkOrder := bytes[16:20]                        // 4字节网络字节序
	xmlLength := recoverNetworkBytesOrder(networkOrder) // 复刻Java解析网络字节序
	log.Printf("[DEBUG] 微信规范：解析出msg长度: %d", xmlLength)

	// 7. 校验msg长度合法性（复刻Java版逻辑）
	if xmlLength <= 0 || xmlLength > len(bytes)-20 {
		log.Printf("[ERROR] 微信规范：msg长度异常, 解析len: %d, 剩余长度: %d", xmlLength, len(bytes)-20)
		return "", fmt.Errorf("msg长度异常：%d", xmlLength)
	}

	// 8. 提取xml明文和appid（复刻Java版）
	xmlContent := string(bytes[20 : 20+xmlLength])
	fromAppid := string(bytes[20+xmlLength:])
	// 清理AppID首尾空白字符（空格、换行、制表符等），解决肉眼一致但比对失败问题
	fromAppid = strings.TrimSpace(fromAppid)
	log.Printf("[DEBUG] 微信规范：解密出XML明文: %s", xmlContent)
	log.Printf("[DEBUG] 微信规范：解析并清理后AppID: [%s]", fromAppid) // 打印中括号，方便查看是否有隐藏字符

	// 9. 验证AppID（复刻Java版，防止伪造）
	if fromAppid != WechatAppID {
		log.Printf("[ERROR] 微信规范：AppID验证失败, 期望: [%s], 实际: [%s]", WechatAppID, fromAppid)
		return "", fmt.Errorf("AppID验证失败，期望[%s]，实际[%s]", WechatAppID, fromAppid)
	}

	log.Printf("[DEBUG] 微信官方Java版解密成功")
	return xmlContent, nil
}

// WxAesEncrypt 微信官方Java版加密（完全复刻WXBizMsgCrypt.encrypt方法，用于回复消息加密）
func WxAesEncrypt(randomStr, text string) (string, error) {
	log.Printf("[DEBUG] 微信官方Java版加密开始，text长度: %d", len(text))
	// 1. 生成32字节AESKey
	aesKeyBytes, err := base64.StdEncoding.DecodeString(WechatEncodingAESKey + "=")
	if err != nil {
		log.Printf("[ERROR] AESKey Base64解码失败: %v", err)
		return "", fmt.Errorf("AESKey Base64解码失败：%w", err)
	}
	if len(aesKeyBytes) != 32 {
		return "", fmt.Errorf("AESKey长度异常，期望32字节，实际%d字节", len(aesKeyBytes))
	}

	// 2. 构造待加密内容：randomStr + 4B网络字节序(text长度) + text + appid（复刻Java版ByteGroup）
	var byteCollector []byte
	randomStrBytes := []byte(randomStr)
	textBytes := []byte(text)
	networkBytesOrder := getNetworkBytesOrder(len(textBytes))
	appidBytes := []byte(WechatAppID)

	byteCollector = append(byteCollector, randomStrBytes...)
	byteCollector = append(byteCollector, networkBytesOrder...)
	byteCollector = append(byteCollector, textBytes...)
	byteCollector = append(byteCollector, appidBytes...)

	// 3. PKCS7填充（使用修改后的32字节块大小方法）
	unencrypted := PKCS7Pad(byteCollector)
	log.Printf("[DEBUG] 待加密内容PKCS7填充后长度: %d", len(unencrypted))

	// 4. AES-CBC加密（IV=AESKey前16字节，复刻Java版）
	block, err := aes.NewCipher(aesKeyBytes)
	if err != nil {
		log.Printf("[ERROR] 创建AES加密器失败: %v", err)
		return "", fmt.Errorf("创建AES加密器失败：%w", err)
	}
	iv := aesKeyBytes[:16]
	mode := cipher.NewCBCEncrypter(block, iv)
	encrypted := make([]byte, len(unencrypted))
	mode.CryptBlocks(encrypted, unencrypted)

	// 5. Base64编码（复刻Java版）
	base64Encrypted := base64.StdEncoding.EncodeToString(encrypted)
	log.Printf("[DEBUG] 微信官方Java版加密成功，结果长度: %d", len(base64Encrypted))
	return base64Encrypted, nil
}

// 生成16位随机字符串（复刻微信Java版getRandomStr方法）
func getRandomStr() string {
	base := "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	randomBytes := make([]byte, 16)
	_, err := rand.Read(randomBytes)
	if err != nil {
		log.Printf("[ERROR] 生成随机数失败: %v", err)
		// 降级生成（防止随机数生成失败）
		return "1234567890abcdef"
	}
	var sb strings.Builder
	for _, b := range randomBytes {
		sb.WriteByte(base[int(b)%len(base)])
	}
	return sb.String()
}

// createMsgSignature 生成消息签名：兼容/安全模式下回复需要
func createMsgSignature(timestamp, nonce, encryptStr string) string {
	// 按Token、timestamp、nonce、encryptStr字典序排序
	params := []string{WechatToken, timestamp, nonce, encryptStr}
	sort.Strings(params)
	// SHA1加密
	sha1Hash := sha1.New()
	sha1Hash.Write([]byte(strings.Join(params, "")))
	signature := hex.EncodeToString(sha1Hash.Sum(nil))
	log.Printf("[DEBUG] 生成消息签名: %s", signature)
	return signature
}

// checkSignature 微信签名验证：Gin版适配，验证接口有效性（明文/加密模式通用）
func checkSignature(signature, timestamp, nonce string, encryptStr ...string) bool {
	// 加密模式需要把encryptStr加入签名参数
	params := []string{WechatToken, timestamp, nonce}
	if len(encryptStr) > 0 && encryptStr[0] != "" {
		params = append(params, encryptStr[0])
	}
	sort.Strings(params)
	// SHA1加密
	sha1Hash := sha1.New()
	sha1Hash.Write([]byte(strings.Join(params, "")))
	encryptStrRes := hex.EncodeToString(sha1Hash.Sum(nil))
	// 对比签名
	isValid := encryptStrRes == signature
	log.Printf("[DEBUG] 签名验证: 期望=%s, 实际=%s, 结果=%v", encryptStrRes, signature, isValid)
	return isValid
}

// getMapStr 辅助方法：从mxj.Map中安全获取字符串，处理嵌套xml结构，避免类型转换/key不存在报错
func getMapStr(m mxj.Map, key string) string {
	// 首先尝试直接获取
	if val, ok := m[key]; ok {
		if strVal, ok := val.(string); ok {
			return strVal
		}
	}

	// 如果直接获取失败，尝试从xml子节点获取（处理嵌套结构）
	if xmlNode, ok := m["xml"]; ok {
		if xmlMap, ok := xmlNode.(map[string]interface{}); ok {
			if val, ok := xmlMap[key]; ok {
				if strVal, ok := val.(string); ok {
					return strVal
				}
			}
		}
	}

	log.Printf("[DEBUG] 键 '%s' 不存在于 map 中或其xml子节点中", key)
	return ""
}

// parseWechatMsg 解析微信XML消息：Gin中用c.GetRawData()获取体，mxj处理CDATA标签
func parseWechatMsg(xmlData []byte) (WechatMsg, error) {
	log.Printf("[DEBUG] 开始解析XML消息，长度: %d", len(xmlData))
	log.Printf("[DEBUG] XML内容: %s", string(xmlData))

	var msg WechatMsg
	// 解析XML为map，自动处理CDATA，避免原生XML解析的兼容问题
	xmlMap, err := mxj.NewMapXml(xmlData)
	if err != nil {
		log.Printf("[ERROR] XML解析失败: %v", err)
		return msg, fmt.Errorf("XML解析失败：%w", err)
	}

	log.Printf("[DEBUG] 解析出的XML Map: %+v", xmlMap)

	// 安全提取字段，处理可能的嵌套结构，避免key不存在panic
	msg.ToUserName = getMapStr(xmlMap, "ToUserName")
	msg.FromUserName = getMapStr(xmlMap, "FromUserName")
	msg.CreateTime = getMapStr(xmlMap, "CreateTime")
	msg.MsgType = getMapStr(xmlMap, "MsgType")
	msg.MsgId = getMapStr(xmlMap, "MsgId") // 确保解析MsgId，作为幂等键

	// 提取文本消息专属字段
	if msg.MsgType == "text" {
		msg.Content = getMapStr(xmlMap, "Content")
	}

	// 提取事件消息专属字段（个人号核心：关注/取消关注）
	if msg.MsgType == "event" {
		msg.Event = getMapStr(xmlMap, "Event")
	}

	log.Printf("[DEBUG] 解析出的消息: %+v", msg)
	return msg, nil
}

// generateReplyXml 生成微信要求的回复XML：固定格式，包含CDATA，适配Gin响应
func generateReplyXml(msg WechatMsg, replyContent string) string {
	// 微信要求CreateTime为秒级时间戳
	now := strconv.FormatInt(time.Now().Unix(), 10)
	// 微信XML固定模板：To/From需互换（公众号→用户），必须包含CDATA防止特殊字符解析失败
	xmlTpl := `
<xml>
<ToUserName><![CDATA[%s]]></ToUserName>
<FromUserName><![CDATA[%s]]></FromUserName>
<CreateTime>%s</CreateTime>
<MsgType><![CDATA[text]]></MsgType>
<Content><![CDATA[%s]]></Content>
</xml>
`
	replyXml := fmt.Sprintf(xmlTpl, msg.FromUserName, msg.ToUserName, now, replyContent)
	log.Printf("[DEBUG] 生成的回复XML: %s", replyXml)
	return replyXml
}

// WechatHandler Gin核心处理函数
func WechatHandler(c *gin.Context) {
	log.Printf("[INFO] 接收到微信请求，Method: %s, Path: %s", c.Request.Method, c.Request.URL.Path)

	// 记录请求参数
	signature := c.Query("signature")
	timestamp := c.Query("timestamp")
	nonce := c.Query("nonce")
	echostr := c.Query("echostr")
	msgSignature := c.Query("msg_signature")

	log.Printf("[DEBUG] 请求参数: signature=%s, timestamp=%s, nonce=%s, echostr=%s, msg_signature=%s",
		signature, timestamp, nonce, echostr, msgSignature)

	// 跨域配置（可选，防止微信推送时的跨域拦截）
	c.Header("Access-Control-Allow-Origin", "*")
	c.Header("Access-Control-Allow-Methods", "GET,POST")
	c.Header("Access-Control-Allow-Headers", "Content-Type")

	switch c.Request.Method {
	case http.MethodGet:
		log.Printf("[INFO] 处理GET请求（接口验证）")

		// 1. GET请求：微信接口有效性验证（明文/加密模式通用）
		// 验证签名：加密模式用msg_signature，明文模式用signature
		var signOk bool
		if msgSignature != "" {
			// 兼容/安全模式：验证msg_signature，需解密echostr
			log.Printf("[DEBUG] 加密模式验证")
			signOk = checkSignature(msgSignature, timestamp, nonce, echostr)
			if signOk {
				// 解密echostr得到真实的验证字符串
				plainEchostr, err := WxAesDecrypt(echostr)
				if err != nil {
					log.Printf("[ERROR] echostr解密失败: %v", err)
					c.String(http.StatusBadRequest, "echostr解密失败：%v", err)
					return
				}
				log.Printf("[INFO] 验证成功，返回解密后的echostr: %s", plainEchostr)
				c.String(http.StatusOK, plainEchostr)
				return
			}
		} else {
			// 明文模式：直接验证signature
			log.Printf("[DEBUG] 明文模式验证")
			signOk = checkSignature(signature, timestamp, nonce)
			if signOk {
				log.Printf("[INFO] 验证成功，返回echostr: %s", echostr)
				c.String(http.StatusOK, echostr)
				return
			}
		}
		// 签名验证失败
		log.Printf("[ERROR] 签名验证失败")
		c.String(http.StatusBadRequest, "签名验证失败：token/EncodingAESKey不匹配/参数错误")

	case http.MethodPost:
		log.Printf("[INFO] 处理POST请求（消息处理）")

		// 2. POST请求：接收用户消息，处理并返回自动回复（支持明文/加密模式）
		xmlData, err := c.GetRawData() // 获取原始请求体
		if err != nil {
			log.Printf("[ERROR] 获取消息体失败: %v", err)
			c.String(http.StatusBadRequest, "获取消息体失败：%v", err)
			return
		}

		log.Printf("[DEBUG] 接收到的原始XML数据长度: %d", len(xmlData))
		log.Printf("[DEBUG] 原始XML数据: %s", string(xmlData))

		// 获取加密模式相关参数
		var plainXmlStr string // 原始明文XML

		// 判断是否为加密模式（有msg_signature且能解析出Encrypt字段即为加密模式）
		var encryptMsg WxEncryptMsg
		if err := xml.Unmarshal(xmlData, &encryptMsg); err == nil && encryptMsg.Encrypt != "" && msgSignature != "" {
			log.Printf("[DEBUG] 检测到加密模式，Encrypt字段存在")

			// 兼容/安全模式：1. 验证消息签名 2. 解密密文得到明文XML
			if !checkSignature(msgSignature, timestamp, nonce, encryptMsg.Encrypt) {
				log.Printf("[ERROR] 消息签名验证失败")
				c.String(http.StatusBadRequest, "消息签名验证失败")
				return
			}

			// 解密Encrypt字段得到原始XML
			plainXmlStr, err = WxAesDecrypt(encryptMsg.Encrypt)
			if err != nil {
				log.Printf("[ERROR] 消息解密失败: %v", err)
				c.String(http.StatusInternalServerError, "消息解密失败：%v", err)
				return
			}
		} else {
			log.Printf("[DEBUG] 检测到明文模式，直接使用原始XML")
			// 明文模式：直接使用原始XML
			plainXmlStr = string(xmlData)
		}

		// 解析明文XML为消息结构体
		msg, err := parseWechatMsg([]byte(plainXmlStr))
		if err != nil {
			log.Printf("[ERROR] 解析消息失败: %v", err)
			c.String(http.StatusInternalServerError, "解析消息失败：%v", err)
			return
		}

		// -------------------------- 自定义自动回复逻辑（仅修改短信指令部分）--------------------------
		var replyContent string
		switch msg.MsgType {
		case "event":
			if msg.Event == "subscribe" {
				replyContent = "🎉 欢迎关注我的个人公众号\n我是Gin框架开发的加密版自动回复机器人\n✨ 支持：\n1. 发送「你好/哈喽」打招呼\n2. 发送「菜单」看功能\n3. 发送「openid」查看openid\n4. 发送「/发短信 设备名 目标号码 内容」可发mqtt短信\n 发送任意文字和我互动"
			} else {
				replyContent = "收到你的事件消息啦～目前仅支持关注互动哦～"
			}
		case "text":
			content := msg.Content
			log.Printf("[DEBUG] 收到文本消息: %s, MsgId: %s", content, msg.MsgId)
			switch {
			case content == "你好" || content == "哈喽" || content == "hi" || content == "Hi":
				replyContent = "你好呀，很高兴和你聊天"
			case content == "菜单" || content == "功能":
				replyContent = "功能菜单\n1. 发送「你好/哈喽」打招呼\n2.发送「菜单」看功能\n3. 发送「openid」查看openid\n4. 发送「/发短信 设备名 目标号码 内容」可发mqtt短信\n发送任意文字 - 重复你的消息"
			case content == "帮助" || content == "客服":
				replyContent = "有问题直接说就好，功能还在弄，后面会加新的"
			case strings.EqualFold(content, "openid"): // 忽略大小写比较
				replyContent = fmt.Sprintf("%s", msg.FromUserName)
			case strings.HasPrefix(content, "/发短信 "):
				// 获取管理员 OpenID 列表
				adminOpenIDs, err := util.GetConfigValueAsStringSlice("admin.openid")
				if err != nil {
					log.Printf("[ERROR] 获取管理员 OpenID 列表失败: %v", err)
					replyContent = "系统错误，请稍后再试"
					break
				}

				// 检查当前用户是否为管理员
				isAdmin := false
				for _, adminOpenID := range adminOpenIDs {
					if adminOpenID == msg.FromUserName {
						isAdmin = true
						break
					}
				}

				if !isAdmin {
					replyContent = "该操作需管理员权限，麻烦联系公众号管理员操作哦～"
					break
				}

				// 解析短信指令
				parts := strings.Fields(content)
				if len(parts) >= 4 {
					device := parts[1]
					phone := parts[2]
					smsContent := strings.Join(parts[3:], " ")

					// 核心修改：传入微信MsgId作为幂等键，调用改造后的SendSmsViaMqtt
					// 此方法已做极致优化，耗时<500ms，确保5秒内返回微信，避免重试
					result, err := client.SendSmsViaMqtt(msg.MsgId, device, phone, smsContent)
					if err != nil {
						replyContent = fmt.Sprintf("发送短信失败：%s", err.Error())
					} else {
						replyContent = fmt.Sprintf("短信指令处理结果：%s\n设备：%s，手机号：%s", result, device, phone)
					}
				} else {
					replyContent = "短信指令格式错误，请按照格式：/发短信 [设备名称] [手机号] [短信内容]"
				}

			default:
				replyContent = fmt.Sprintf("我收到你的消息啦：%s\n发送「菜单」看看我的功能吧", content)
			}
		default:
			replyContent = "收到你的非文本消息啦～目前仅支持文本互动，发文字和我聊天吧"
		}
		log.Printf("[DEBUG] 生成的回复内容: %s", replyContent)

		// 生成明文回复XML
		plainReplyXml := generateReplyXml(msg, replyContent)

		// 判断是否需要加密回复（有msg_signature即为加密模式）
		if msgSignature != "" {
			log.Printf("[DEBUG] 使用加密模式回复")

			// 兼容/安全模式：加密回复（复刻微信Java版encryptMsg方法）
			encryptReply, err := WxAesEncrypt(getRandomStr(), plainReplyXml)
			if err != nil {
				log.Printf("[ERROR] 回复加密失败: %v", err)
				c.String(http.StatusInternalServerError, "回复加密失败：%v", err)
				return
			}
			// 生成消息签名（复刻Java版SHA1.getSHA1，参数顺序：token, timestamp, nonce, encrypt）
			replySignature := createMsgSignature(timestamp, nonce, encryptReply)
			// 构造加密回复XML（和微信官方格式一致，无多余缩进）
			replyMsg := WxReplyEncryptMsg{
				Encrypt:      encryptReply,
				MsgSignature: replySignature,
				TimeStamp:    timestamp,
				Nonce:        nonce,
			}
			// 序列化XML（无缩进，避免微信解析失败）
			replyXml, err := xml.Marshal(replyMsg)
			if err != nil {
				log.Printf("[ERROR] 回复XML序列化失败: %v", err)
				c.String(http.StatusInternalServerError, "回复XML序列化失败：%v", err)
				return
			}
			// 返回加密后的XML（指定utf-8编码）
			c.Header("Content-Type", "application/xml; charset=utf-8")
			c.Data(http.StatusOK, "application/xml; charset=utf-8", replyXml)
		} else {
			log.Printf("[DEBUG] 使用明文模式回复")
			// 明文模式：直接返回明文XML
			log.Printf("[INFO] 明文模式回复成功，XML长度: %d", len(plainReplyXml))
			c.Data(http.StatusOK, "application/xml; charset=utf-8", []byte(plainReplyXml))
		}

	default:
		// 拒绝GET/POST以外的请求方法
		log.Printf("[ERROR] 不支持的HTTP方法: %s", c.Request.Method)
		c.String(http.StatusMethodNotAllowed, "仅支持GET/POST请求")
	}
}
