package dto

// EpgProgram 表示 EPG 节目信息
type EpgProgramDto struct {
	Start string `json:"start" gorm:"column:start;type:varchar(20);comment:开始时间 格式HH:mm"`
	End   string `json:"end" gorm:"column:end;type:varchar(20);comment:结束时间 格式HH:mm"`
	Title string `json:"title" gorm:"column:title;type:varchar(300);comment:标题"`
	Desc  string `json:"desc" gorm:"column:desc;type:varchar(500);comment:描述"`
}
