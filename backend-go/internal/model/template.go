package model

import "strings"

// 评价模板编码
const (
	TemplateTheory   = "theory"   // 理论课听评课表
	TemplatePractice = "practice" // 实践教学评价表
	TemplateCommon   = "common"   // 通用分组（所有模板共享：考勤/评语等）
)

// NormalizeTemplate 空值/未知模板一律回落到理论课，保证存量任务口径不变。
func NormalizeTemplate(code string) string {
	switch code {
	case TemplatePractice:
		return TemplatePractice
	case TemplateTheory:
		return TemplateTheory
	default:
		return TemplateTheory
	}
}

// ValidGroupTemplate 分组可选模板：common 通用 / theory 理论课 / practice 实践教学。
// 分组不接受空值，由调用方决定默认值。
func ValidGroupTemplate(code string) bool {
	switch code {
	case TemplateCommon, TemplateTheory, TemplatePractice:
		return true
	default:
		return false
	}
}

// ValidTaskTemplate 任务可选模板：仅 theory / practice。
// 空值由调用方按缺省理论课处理；非空非法值必须拒绝，避免静默归一掩盖调用方错误。
func ValidTaskTemplate(code string) bool {
	switch code {
	case TemplateTheory, TemplatePractice:
		return true
	default:
		return false
	}
}

// InferTemplateByCourseNature 按教务课程性质推断模板：含「实践」即为实践教学，其余理论课。
// 当前教务取值为「专业实践课 / 创新实践类选修课」，两者都会命中实践模板。
func InferTemplateByCourseNature(nature string) string {
	if strings.Contains(nature, "实践") {
		return TemplatePractice
	}
	return TemplateTheory
}

// InferTemplateByCourseName 课程性质缺失时按课程名兜底推断：
// 实践/实验/实习/实训/课程设计/毕业设计 → 实践教学，其余理论课。
func InferTemplateByCourseName(name string) string {
	for _, kw := range []string{"实践", "实验", "实习", "实训", "课程设计", "毕业设计"} {
		if strings.Contains(name, kw) {
			return TemplatePractice
		}
	}
	return TemplateTheory
}

// TemplateName 模板展示名（未知/空值按理论课，与 NormalizeTemplate 口径一致）。
func TemplateName(code string) string {
	if NormalizeTemplate(code) == TemplatePractice {
		return "实践教学"
	}
	return "理论课"
}
