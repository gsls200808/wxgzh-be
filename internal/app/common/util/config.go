package util

import (
	"fmt"
	"gopkg.in/yaml.v3"
	"io/ioutil"
	"log"
	_ "reflect"
	"strconv"
	"strings"
)

// ConfigMap 用于存储解析后的配置项
var ConfigMap map[string]interface{}

// 初始化配置
func init() {
	ConfigMap = make(map[string]interface{})
	if err := loadConfig("configs/application.yaml"); err != nil {
		log.Fatalf("Failed to load configuration: %v", err)
	}
}

// loadConfig 读取并解析 YAML 配置文件
func loadConfig(filePath string) error {
	// 读取文件内容
	data, err := ioutil.ReadFile(filePath)
	if err != nil {
		return err
	}

	// 解析 YAML 内容到 ConfigMap
	if err := yaml.Unmarshal(data, &ConfigMap); err != nil {
		return err
	}

	return nil
}

func GetNestedConfigValue(keys []string, data map[string]interface{}) (interface{}, bool) {
	if len(keys) == 0 {
		return nil, false
	}

	key := keys[0]
	value, exists := data[key]
	if !exists {
		return nil, false
	}

	if len(keys) == 1 {
		return value, true
	}

	nextMap, ok := value.(map[string]interface{})
	if !ok {
		return nil, false
	}

	return GetNestedConfigValue(keys[1:], nextMap)
}

// GetConfigValue 获取配置值
func GetConfigValue(key string) (interface{}, error) {
	keys := strings.Split(key, ".")
	value, found := GetNestedConfigValue(keys, ConfigMap)
	if !found {
		return nil, fmt.Errorf("key %s not found in configuration", key)
	}
	return value, nil
}

// GetConfigValueAsString 获取字符串配置值，并支持数字类型自动转字符串
func GetConfigValueAsString(key string) (string, error) {
	val, err := GetConfigValue(key)
	if err != nil {
		return "", err
	}

	switch v := val.(type) {
	case string:
		return v, nil
	case int, int32, int64:
		return fmt.Sprintf("%d", v), nil
	case float32, float64:
		return fmt.Sprintf("%.0f", v), nil // 去掉小数部分
	case bool:
		return strconv.FormatBool(v), nil
	default:
		return fmt.Sprintf("%v", v), nil // 兜底转换为字符串
	}
}

// GetConfigValueAsInt 获取整数配置值
func GetConfigValueAsInt(key string) (int, error) {
	val, err := GetConfigValue(key)
	if err != nil {
		return 0, err
	}

	switch v := val.(type) {
	case int:
		return v, nil
	case float64: // YAML解析数字时可能返回float64
		return int(v), nil
	case string:
		return strconv.Atoi(v)
	default:
		return 0, fmt.Errorf("config value for key %s is not an integer", key)
	}
}

// GetConfigValueAsBool 获取布尔配置值
func GetConfigValueAsBool(key string) (bool, error) {
	val, err := GetConfigValue(key)
	if err != nil {
		return false, err
	}
	b, ok := val.(bool)
	if !ok {
		return false, fmt.Errorf("config value for key %s is not a boolean", key)
	}
	return b, nil
}

// GetConfigValueAsFloat 获取浮点数配置值
func GetConfigValueAsFloat(key string) (float64, error) {
	val, err := GetConfigValue(key)
	if err != nil {
		return 0, err
	}
	f, ok := val.(float64)
	if !ok {
		return 0, fmt.Errorf("config value for key %s is not a float", key)
	}
	return f, nil
}

// GetConfigValueAsStringSlice 获取字符串切片
func GetConfigValueAsStringSlice(key string) ([]string, error) {
	val, err := GetConfigValue(key)
	if err != nil {
		return nil, err
	}
	slice, ok := val.([]interface{})
	if !ok {
		return nil, fmt.Errorf("config value for key %s is not a slice", key)
	}

	result := make([]string, len(slice))
	for i, item := range slice {
		str, ok := item.(string)
		if !ok {
			return nil, fmt.Errorf("config value for key %s contains non-string elements", key)
		}
		result[i] = str
	}
	return result, nil
}

// GetGenericList 从配置文件中提取指定路径下的列表，返回通用的 map 列表
func GetGenericList(key string) ([]map[string]interface{}, error) {
	// 获取配置项
	list, err := GetConfigValue(key)
	if err != nil {
		return nil, fmt.Errorf("failed to get config key %s: %v", key, err)
	}

	// 断言为切片类型
	slice, ok := list.([]interface{})
	if !ok {
		return nil, fmt.Errorf("config key %s is not a slice", key)
	}

	// 构建通用列表
	var genericList []map[string]interface{}
	for _, item := range slice {
		// 断言为 map 类型
		itemMap, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		genericList = append(genericList, itemMap)
	}

	return genericList, nil
}
