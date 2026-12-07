package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"backend-go/internal/model"

	"gorm.io/gorm"
)

// Stats 统计业务
type Stats struct{}

func NewStats() *Stats { return &Stats{} }

// TeacherStatItem 教师统计输出（对齐旧端字段）
type TeacherStatItem struct {
	TeacherID            int      `json:"teacher_id"`
	TeacherName          string   `json:"teacher_name"`
	UserNo               string   `json:"user_no"`
	CollegeName          *string  `json:"college_name"`
	TeachingCollegeNames []string `json:"teaching_college_names,omitempty"`
	TotalTasks           int64    `json:"total_tasks"`
	EvaluatedTasks       int64    `json:"evaluated_tasks"`
	PendingTasks         int64    `json:"pending_tasks"`
	TotalEvaluations     int      `json:"total_evaluations"`
	AverageScore         float64  `json:"average_score"`
	EvaluationRate       float64  `json:"evaluation_rate"`
}

// TeacherStatsFilters 教师统计筛选
type TeacherStatsFilters struct {
	CollegeIDs     []int
	Keyword        string
	EvaluatorRoles []string
	Start, End     *time.Time
	Page, PageSize int
}

// TeacherStats 教师评教统计（分页，仅含实际有评教记录的教师，对齐旧端）
func (s *Stats) TeacherStats(db *gorm.DB, viewer *model.User, f TeacherStatsFilters) ([]TeacherStatItem, int64, error) {
	// 未指定日期时，默认按当前学期汇总
	if f.Start == nil && f.End == nil {
		f.Start, f.End = currentSemesterRange(db)
	}
	// 有评教记录的教师 ID（按角色/日期筛选记录集）
	rq := db.Table("evaluation_record r").Joins("JOIN evaluation_task t ON t.id = r.task_id").Where("r.is_deleted = 0")
	if len(f.EvaluatorRoles) > 0 {
		rq = rq.Where("r.evaluator_role IN ?", f.EvaluatorRoles)
	}
	if f.Start != nil {
		rq = rq.Where("t.class_time >= ?", *f.Start)
	}
	if f.End != nil {
		rq = rq.Where("t.class_time < ?", *f.End)
	}
	var teacherIDs []int
	rq.Distinct().Pluck("t.teacher_id", &teacherIDs)
	if len(teacherIDs) == 0 {
		return []TeacherStatItem{}, 0, nil
	}

	uq := db.Model(&model.User{}).Where("status = 1 AND id IN ?", teacherIDs)
	// 数据范围：教师只见自己；其余按学院范围（主学院或授课学院）
	isTeacherOnly := viewer.HasRole(model.RoleTeacher) && !IsAdminRole(viewer) && !IsSupervisor(viewer)
	var effectiveCollegeFilter []int
	scope := AccessibleCollegeIDs(viewer)
	if isTeacherOnly {
		uq = uq.Where("id = ?", viewer.ID)
	} else if scope != nil {
		if len(scope) == 0 {
			return []TeacherStatItem{}, 0, nil
		}
		uq = whereTeacherCollegeIn(uq, "user", scope)
		effectiveCollegeFilter = scope
	}
	if len(f.CollegeIDs) > 0 {
		ids := f.CollegeIDs
		if !isTeacherOnly && scope != nil {
			ids = intersectIDs(ids, scope)
			if len(ids) == 0 {
				return []TeacherStatItem{}, 0, nil
			}
		}
		uq = whereTeacherCollegeIn(uq, "user", ids)
		effectiveCollegeFilter = ids
	}
	if f.Keyword != "" {
		uq = uq.Where("username LIKE ?", "%"+f.Keyword+"%")
	}

	var total int64
	if err := uq.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var teachers []model.User
	if err := uq.Preload("College").Preload("TeachingColleges.College").Order("id ASC").
		Offset((f.Page - 1) * f.PageSize).Limit(f.PageSize).Find(&teachers).Error; err != nil {
		return nil, 0, err
	}

	scoreCodes := scoreDimCodeSet(db)

	// 预取：本页教师的任务与评教记录各一次 IN 查询，避免随行数线性增长的 N+1
	pageTeacherIDs := make([]int, 0, len(teachers))
	for _, t := range teachers {
		pageTeacherIDs = append(pageTeacherIDs, t.ID)
	}
	tasksByTeacher := tasksByTeacherIDs(db, pageTeacherIDs, f.Start, f.End)
	allTaskIDs := make([]int, 0)
	for _, ts := range tasksByTeacher {
		for _, tk := range ts {
			allTaskIDs = append(allTaskIDs, tk.ID)
		}
	}
	recordsByTask := recordsByTaskIDs(db, allTaskIDs, f.EvaluatorRoles)

	out := make([]TeacherStatItem, 0, len(teachers))
	for _, t := range teachers {
		// 全部任务（含已删除，仅用于取评教记录，与评教记录页口径一致：记录不随任务删除消失）
		// 有学院范围时只保留该授课学院下的任务
		tasks := filterTasksByCollege(tasksByTeacher[t.ID], t.CollegeID, effectiveCollegeFilter)
		// 生效任务（仅未删除，用于任务计数，与任务列表页口径一致）
		active := make([]model.EvaluationTask, 0, len(tasks))
		for _, tk := range tasks {
			if !tk.IsDeleted {
				active = append(active, tk)
			}
		}

		var records []model.EvaluationRecord
		for _, tk := range tasks {
			records = append(records, recordsByTask[tk.ID]...)
		}
		if len(records) == 0 {
			continue // 旧端：无符合记录的教师跳过
		}

		evaluated, pending := int64(0), int64(0)
		for _, tk := range active {
			switch tk.Status {
			case model.TaskStatusEvaluated:
				evaluated++
			case model.TaskStatusPending:
				pending++
			}
		}
		rate := 0.0
		if len(active) > 0 {
			rate = round2(float64(evaluated) / float64(len(active)) * 100)
		}
		var collegeName *string
		if t.College != nil {
			collegeName = &t.College.Name
		}
		teachingNames := make([]string, 0, len(t.TeachingColleges))
		for _, tc := range t.TeachingColleges {
			if tc.College != nil {
				teachingNames = append(teachingNames, tc.College.Name)
			}
		}
		out = append(out, TeacherStatItem{
			TeacherID: t.ID, TeacherName: t.Username, UserNo: t.UserNo,
			CollegeName: collegeName, TeachingCollegeNames: teachingNames,
			TotalTasks: int64(len(active)), EvaluatedTasks: evaluated, PendingTasks: pending,
			TotalEvaluations: len(records), AverageScore: recordsAvgScore(records, scoreCodes),
			EvaluationRate: rate,
		})
	}
	return out, total, nil
}

// Overview 首页大盘（返回结构与旧端一致：users/organization/tasks/evaluations 嵌套）
// 未传 start/end 时取当前学期（semester 为空则按配置/日期推断）；tasks/evaluations 按学期 class_time 范围统计（对齐 CollegeStats 口径）
func (s *Stats) Overview(db *gorm.DB, viewer *model.User, semester string, start, end *time.Time) (map[string]interface{}, error) {
	if start == nil && end == nil {
		if semester == "" {
			semester, _ = currentSemesterOf(db)
		}
		start, end = semesterRangeOf(db, semester)
	}

	// 数据范围
	scope := AccessibleCollegeIDs(viewer)
	limitTeacher := func(q *gorm.DB) *gorm.DB {
		if scope != nil {
			if len(scope) == 0 {
				return q.Where("1 = 0")
			}
			return q.Where("college_id IN ?", scope)
		}
		return q
	}

	// 用户统计（含多角色）
	var totalUsers, totalTeachers, totalSupervisors int64
	teacherCond := "(user.role = 'teacher' OR EXISTS (SELECT 1 FROM user_role ur WHERE ur.user_id = user.id AND ur.role = 'teacher'))"
	supervisorCond := "(user.role IN ('supervisor','school_supervisor','college_supervisor') OR EXISTS (SELECT 1 FROM user_role ur WHERE ur.user_id = user.id AND ur.role IN ('supervisor','school_supervisor','college_supervisor')))"
	limitTeacher(db.Table("user").Where("status = 1")).Count(&totalUsers)
	limitTeacher(db.Table("user").Where("status = 1 AND " + teacherCond)).Count(&totalTeachers)
	limitTeacher(db.Table("user").Where("status = 1 AND " + supervisorCond)).Count(&totalSupervisors)

	// 组织架构
	var totalCampuses, totalColleges int64
	db.Table("campus").Where("status = 1").Count(&totalCampuses)
	collegeQ := db.Table("college").Where("status = 1")
	if scope != nil {
		if len(scope) == 0 {
			collegeQ = collegeQ.Where("1 = 0")
		} else {
			collegeQ = collegeQ.Where("id IN ?", scope)
		}
	}
	collegeQ.Count(&totalColleges)

	// 任务统计（按学期 class_time 范围）
	taskQ := db.Table("evaluation_task").Where("is_deleted = 0")
	if scope != nil {
		if len(scope) == 0 {
			taskQ = taskQ.Where("1 = 0")
		} else {
			taskQ = taskQ.Where(TaskCollegeExpr("evaluation_task")+" IN ?", scope)
		}
	}
	if start != nil {
		taskQ = taskQ.Where("class_time >= ?", *start)
	}
	if end != nil {
		taskQ = taskQ.Where("class_time < ?", *end)
	}
	var totalTasks, evaluatedTasks, pendingTasks int64
	taskQ.Session(&gorm.Session{}).Count(&totalTasks)
	taskQ.Session(&gorm.Session{}).Where("status = 2").Count(&evaluatedTasks)
	taskQ.Session(&gorm.Session{}).Where("status = 1").Count(&pendingTasks)

	// 评教记录（按学期归属任务统计）
	var totalEvaluations int64
	evalQ := db.Table("evaluation_record r").
		Joins("JOIN evaluation_task t ON t.id = r.task_id").
		Where("r.is_deleted = 0")
	if scope != nil {
		if len(scope) == 0 {
			evalQ = evalQ.Where("1 = 0")
		} else {
			evalQ = evalQ.Where(TaskCollegeExpr("t")+" IN ?", scope)
		}
	}
	if start != nil {
		evalQ = evalQ.Where("t.class_time >= ?", *start)
	}
	if end != nil {
		evalQ = evalQ.Where("t.class_time < ?", *end)
	}
	evalQ.Count(&totalEvaluations)

	evalRate := 0.0
	if totalTasks > 0 {
		evalRate = round2(float64(evaluatedTasks) / float64(totalTasks) * 100)
	}

	return map[string]interface{}{
		"semester": semester,
		"users": map[string]interface{}{
			"total": totalUsers, "teachers": totalTeachers, "supervisors": totalSupervisors,
		},
		"organization": map[string]interface{}{
			"campuses": totalCampuses, "colleges": totalColleges,
		},
		"tasks": map[string]interface{}{
			"total": totalTasks, "evaluated": evaluatedTasks,
			"pending": pendingTasks, "evaluation_rate": evalRate,
		},
		"evaluations": map[string]interface{}{
			"total": totalEvaluations,
		},
	}, nil
}

func round2(f float64) float64 {
	return float64(int(f*100+0.5)) / 100
}

// ---------- 统计通用辅助 ----------

// currentSemesterOf 当前学期（配置优先，否则按日期推算）
func currentSemesterOf(db *gorm.DB) (string, *time.Time) {
	var cfg model.SemesterConfig
	if err := db.Where("is_current = 1").First(&cfg).Error; err == nil {
		st := cfg.StartDate.ToTime()
		return cfg.Semester, &st
	}
	now := time.Now()
	y := now.Year()
	switch {
	case now.Month() >= 8:
		return fmt.Sprintf("%d-%d-1", y, y+1), timePtr(time.Date(y, 9, 1, 0, 0, 0, 0, time.Local))
	case now.Month() >= 2:
		return fmt.Sprintf("%d-%d-2", y-1, y), timePtr(time.Date(y, 2, 1, 0, 0, 0, 0, time.Local))
	default:
		return fmt.Sprintf("%d-%d-1", y-1, y), timePtr(time.Date(y-1, 9, 1, 0, 0, 0, 0, time.Local))
	}
}

func timePtr(t time.Time) *time.Time { return &t }

// semesterRange 学期代码 -> 起止日期
func semesterRange(semester string) (*time.Time, *time.Time) {
	var sy, ey, term int
	if _, err := fmt.Sscanf(semester, "%d-%d-%d", &sy, &ey, &term); err != nil {
		return nil, nil
	}
	if term == 1 {
		return timePtr(time.Date(sy, 9, 1, 0, 0, 0, 0, time.Local)),
			timePtr(time.Date(ey, 2, 1, 0, 0, 0, 0, time.Local))
	}
	return timePtr(time.Date(ey, 2, 1, 0, 0, 0, 0, time.Local)),
		timePtr(time.Date(ey, 9, 1, 0, 0, 0, 0, time.Local))
}

// semesterRangeOf 学期代码 -> 起止日期（优先取 semester_config 开学日期，未配置回退默认推断）
func semesterRangeOf(db *gorm.DB, semester string) (*time.Time, *time.Time) {
	if semester == "" {
		semester, _ = currentSemesterOf(db)
	}
	var cfg model.SemesterConfig
	if err := db.Where("semester = ?", semester).First(&cfg).Error; err == nil {
		start := cfg.StartDate.ToTime()
		return timePtr(start), timePtr(start.AddDate(0, 0, semesterDurationDays(cfg.Weeks)))
	}
	return semesterRange(semester)
}

// currentSemesterRange 当前学期默认区间（后端兜底：未传日期时按当前学期汇总）
func currentSemesterRange(db *gorm.DB) (*time.Time, *time.Time) {
	semester, _ := currentSemesterOf(db)
	return semesterRangeOf(db, semester)
}

// teachersWithCourses 学期内有课（有实际课程明细）的教师集合
func teachersWithCourses(db *gorm.DB, teacherIDs []int, semester string) map[int]bool {
	set := map[int]bool{}
	if len(teacherIDs) == 0 {
		return set
	}
	type row struct {
		TeacherID int
	}
	var rows []row
	db.Table("course_schedule cs").
		Joins("JOIN course_schedule_detail d ON d.schedule_id = cs.id").
		Where("cs.teacher_id IN ? AND cs.semester = ? AND cs.is_current = 1", teacherIDs, semester).
		Distinct().Select("cs.teacher_id").Scan(&rows)
	for _, r := range rows {
		set[r.TeacherID] = true
	}
	return set
}

// scoreDimCodeSet 启用的 score 维度编码集合
func scoreDimCodeSet(db *gorm.DB) map[string]bool {
	m := map[string]bool{}
	for _, d := range loadActiveDimensions(db) {
		if d.FieldType == model.FieldScore {
			m[d.Code] = true
		}
	}
	return m
}

// recordsAvgScore 记录平均分（对齐旧端 _calc_average_score，无数据返回 0）。
//
// 「0 分记录」统计口径（与旧端保持一致，此处显式记录，避免口径漂移）：
//  1. 单维度 0 分**计入**该记录合计：0 是有效作答，不会被丢弃，会拉低该记录合计；
//  2. 整条记录合计为 0 时被**跳过**：不计入平均分分子，也不计入分母 cnt
//     （覆盖「所有评分维度都填 0」与「所有评分维度都未作答/非数值」两种情况，
//     二者在数据上不可区分，故按同一口径处理）；
//  3. 未作答或非数值维度不计入合计，也不按满分补齐。
//
// 因此平均分 = 合计 > 0 的记录的平均值，全 0 分记录不参与计算。
func recordsAvgScore(recs []model.EvaluationRecord, scoreCodes map[string]bool) float64 {
	if len(recs) == 0 {
		return 0
	}
	var sum float64
	var cnt int
	for i := range recs {
		var values map[string]interface{}
		if len(recs[i].DimensionValues) == 0 {
			continue
		}
		if err := json.Unmarshal(recs[i].DimensionValues, &values); err != nil {
			continue
		}
		total := 0.0
		for code, v := range values {
			if scoreCodes[code] {
				if f, ok := toFloat(v); ok {
					total += f
				}
			}
		}
		if total > 0 {
			sum += total
			cnt++
		}
	}
	if cnt == 0 {
		return 0
	}
	return round2(sum / float64(cnt))
}

// teacherCondAlias 教师条件（主角色或多角色关联），alias 为 user 表别名
func teacherCondAlias(alias string) string {
	return "(" + alias + ".role = 'teacher' OR EXISTS (SELECT 1 FROM user_role ur WHERE ur.user_id = " + alias + ".id AND ur.role = 'teacher'))"
}

// collegeScopeFor 统计用的学院范围：教师仅主学院；nil 表示全校
func collegeScopeFor(viewer *model.User) []int {
	if viewer.HasRole(model.RoleTeacher) && !IsAdminRole(viewer) && !IsSupervisor(viewer) {
		if viewer.CollegeID == nil {
			return []int{}
		}
		return []int{*viewer.CollegeID}
	}
	return AccessibleCollegeIDs(viewer)
}

// taskStatsInput 任务统计条件
type taskStatsInput struct {
	TeacherIDs     []int
	CollegeIDs     []int // 任务授课学院范围（非空时优先于 TeacherIDs 的任务过滤）
	ClassStart     *time.Time
	ClassEnd       *time.Time
	EvaluatorRoles []string
}

// taskCollegeOf 任务学院：授课快照 > 人事快照 > 教师主学院（调用方已预取教师时传入）
func taskCollegeOf(tk model.EvaluationTask, teacherCollegeID *int) *int {
	if tk.CourseCollegeID != nil {
		return tk.CourseCollegeID
	}
	if tk.TeacherCollegeID != nil {
		return tk.TeacherCollegeID
	}
	return teacherCollegeID
}

// filterTasksByCollege 按任务授课学院过滤（filter 为 nil 表示不过滤）
func filterTasksByCollege(tasks []model.EvaluationTask, teacherCollegeID *int, filter []int) []model.EvaluationTask {
	if filter == nil {
		return tasks
	}
	out := make([]model.EvaluationTask, 0, len(tasks))
	for _, tk := range tasks {
		c := taskCollegeOf(tk, teacherCollegeID)
		if c != nil && containsInt(filter, *c) {
			out = append(out, tk)
		}
	}
	return out
}

// taskStatsFor 任务与评教统计（返回任务数、已评、待评、记录数、任务ID）
func taskStatsFor(db *gorm.DB, in taskStatsInput) (total, evaluated, pending, evaluations int64, taskIDs []int) {
	q := db.Model(&model.EvaluationTask{}).Where("is_deleted = 0")
	if len(in.TeacherIDs) > 0 {
		q = q.Where("teacher_id IN ?", in.TeacherIDs)
	}
	if len(in.CollegeIDs) > 0 {
		q = q.Where(TaskCollegeExpr("evaluation_task")+" IN ?", in.CollegeIDs)
	}
	if len(in.TeacherIDs) == 0 && len(in.CollegeIDs) == 0 {
		return 0, 0, 0, 0, nil
	}
	if in.ClassStart != nil {
		q = q.Where("class_time >= ?", *in.ClassStart)
	}
	if in.ClassEnd != nil {
		q = q.Where("class_time < ?", *in.ClassEnd)
	}
	q.Session(&gorm.Session{}).Count(&total)
	q.Session(&gorm.Session{}).Where("status = 2").Count(&evaluated)
	q.Session(&gorm.Session{}).Where("status = 1").Count(&pending)
	q.Session(&gorm.Session{}).Pluck("id", &taskIDs)
	// 评教记录数按记录维度统计：不因任务被软删而排除（记录是既成评教事实，
	// 存续独立于排课安排）；任务数/已评/待评仍是任务维度口径（见上方 q）。
	rq := db.Table("evaluation_record r").
		Joins("JOIN evaluation_task t ON t.id = r.task_id").
		Where("r.is_deleted = 0")
	if len(in.TeacherIDs) > 0 {
		rq = rq.Where("t.teacher_id IN ?", in.TeacherIDs)
	}
	if len(in.CollegeIDs) > 0 {
		rq = rq.Where(TaskCollegeExpr("t")+" IN ?", in.CollegeIDs)
	}
	if in.ClassStart != nil {
		rq = rq.Where("t.class_time >= ?", *in.ClassStart)
	}
	if in.ClassEnd != nil {
		rq = rq.Where("t.class_time < ?", *in.ClassEnd)
	}
	if len(in.EvaluatorRoles) > 0 {
		rq = rq.Where("r.evaluator_role IN ?", in.EvaluatorRoles)
	}
	rq.Count(&evaluations)
	return
}

// distinctTeachersWithTasks 有任务的去重教师数
func distinctTeachersWithTasks(db *gorm.DB, teacherIDs, collegeIDs []int, start, end *time.Time) int64 {
	var cnt int64
	if len(teacherIDs) == 0 && len(collegeIDs) == 0 {
		return 0
	}
	q := db.Model(&model.EvaluationTask{}).Where("is_deleted = 0")
	if len(teacherIDs) > 0 {
		q = q.Where("teacher_id IN ?", teacherIDs)
	}
	if len(collegeIDs) > 0 {
		q = q.Where(TaskCollegeExpr("evaluation_task")+" IN ?", collegeIDs)
	}
	if start != nil {
		q = q.Where("class_time >= ?", *start)
	}
	if end != nil {
		q = q.Where("class_time < ?", *end)
	}
	q.Distinct().Count(&cnt)
	return cnt
}

// collegeTeacherIDs 学院下的在岗教师（人事学院 或 授课学院命中）
func collegeTeacherIDs(db *gorm.DB, collegeIDs []int) ([]model.User, []int) {
	if len(collegeIDs) == 0 {
		return nil, nil
	}
	q := db.Where("status = 1 AND " + teacherCondAlias("user"))
	q = whereTeacherCollegeIn(q, "user", collegeIDs)
	var users []model.User
	q.Preload("College").Preload("TeachingColleges.College").Find(&users)
	ids := make([]int, 0, len(users))
	for _, u := range users {
		ids = append(ids, u.ID)
	}
	return users, ids
}

// collegeTeacherPairs 学院 -> 关联教师（人事学院 + 授课学院，双维度去重）。
// 同一教师可同时出现在多个学院下；每个学院内部去重。
func collegeTeacherPairs(db *gorm.DB, collegeIDs []int) map[int][]model.User {
	out := map[int][]model.User{}
	if len(collegeIDs) == 0 {
		return out
	}
	var users []model.User
	q := db.Where("status = 1 AND " + teacherCondAlias("user"))
	q = whereTeacherCollegeIn(q, "user", collegeIDs)
	q.Preload("College").Preload("TeachingColleges.College").Find(&users)
	allowed := map[int]bool{}
	for _, id := range collegeIDs {
		allowed[id] = true
	}
	for _, u := range users {
		seen := map[int]bool{}
		add := func(collegeID int) {
			if !allowed[collegeID] || seen[collegeID] {
				return
			}
			seen[collegeID] = true
			out[collegeID] = append(out[collegeID], u)
		}
		if u.CollegeID != nil {
			add(*u.CollegeID)
		}
		for _, tc := range u.TeachingColleges {
			add(tc.CollegeID)
		}
	}
	return out
}

// ---------- 批量预取（消除统计接口的 N+1） ----------

// tasksByTeacherIDs 按教师 ID 集合一次取回任务，按 teacher_id 分组。
// 不加 is_deleted 过滤（调用方各自按需判断），与逐条查询的口径保持一致。
func tasksByTeacherIDs(db *gorm.DB, teacherIDs []int, start, end *time.Time) map[int][]model.EvaluationTask {
	out := map[int][]model.EvaluationTask{}
	if len(teacherIDs) == 0 {
		return out
	}
	q := db.Where("teacher_id IN ?", teacherIDs)
	if start != nil {
		q = q.Where("class_time >= ?", *start)
	}
	if end != nil {
		q = q.Where("class_time < ?", *end)
	}
	var tasks []model.EvaluationTask
	q.Find(&tasks)
	for _, tk := range tasks {
		out[tk.TeacherID] = append(out[tk.TeacherID], tk)
	}
	return out
}

// recordsByTaskIDs 按任务 ID 集合一次取回评教记录（is_deleted = 0），按 task_id 分组
func recordsByTaskIDs(db *gorm.DB, taskIDs []int, roles []string) map[int][]model.EvaluationRecord {
	out := map[int][]model.EvaluationRecord{}
	if len(taskIDs) == 0 {
		return out
	}
	q := db.Where("task_id IN ? AND is_deleted = 0", taskIDs)
	if len(roles) > 0 {
		q = q.Where("evaluator_role IN ?", roles)
	}
	var recs []model.EvaluationRecord
	q.Find(&recs)
	for i := range recs {
		out[recs[i].TaskID] = append(out[recs[i].TaskID], recs[i])
	}
	return out
}

// taskTeacherIDs 按任务 ID 集合取 teacher_id 映射（督导/评价人统计避免逐条查询）
func taskTeacherIDs(db *gorm.DB, taskIDs []int) map[int]int {
	out := map[int]int{}
	if len(taskIDs) == 0 {
		return out
	}
	var rows []struct {
		ID        int
		TeacherID int
	}
	db.Model(&model.EvaluationTask{}).Select("id, teacher_id").Where("id IN ?", taskIDs).Scan(&rows)
	for _, r := range rows {
		out[r.ID] = r.TeacherID
	}
	return out
}

// recordWithTaskTeacher 评教记录 + 其任务的 teacher_id（一次 JOIN 取回，替代逐条查询任务）
type recordWithTaskTeacher struct {
	model.EvaluationRecord
	TaskTeacherID int
}

// groupRecordsByEvaluator 按 evaluator_id 分组（保留查询顺序；evaluator_id 可能为 NULL）
func groupRecordsByEvaluator(rows []recordWithTaskTeacher) map[int][]recordWithTaskTeacher {
	out := make(map[int][]recordWithTaskTeacher, len(rows))
	for _, r := range rows {
		if r.EvaluatorID == nil {
			continue
		}
		out[*r.EvaluatorID] = append(out[*r.EvaluatorID], r)
	}
	return out
}

// recordsOfTasks 按任务顺序汇总记录（顺序稳定，聚合结果与逐任务查询一致）
func recordsOfTasks(tasks []model.EvaluationTask, recordsByTask map[int][]model.EvaluationRecord) []model.EvaluationRecord {
	n := 0
	for _, tk := range tasks {
		n += len(recordsByTask[tk.ID])
	}
	out := make([]model.EvaluationRecord, 0, n)
	for _, tk := range tasks {
		out = append(out, recordsByTask[tk.ID]...)
	}
	return out
}

// ---------- /stats/college ----------

// CollegeStats 学院评教统计
func (s *Stats) CollegeStats(db *gorm.DB, viewer *model.User, collegeID *int, semester string) (map[string]interface{}, error) {
	scope := collegeScopeFor(viewer)
	if scope != nil {
		if len(scope) == 0 {
			return nil, errors.New("您没有所属学院")
		}
		if collegeID != nil {
			allowed := false
			for _, id := range scope {
				if id == *collegeID {
					allowed = true
					break
				}
			}
			if !allowed {
				return nil, errors.New("无权访问该学院数据")
			}
		} else {
			collegeID = &scope[0]
		}
	}

	if semester == "" {
		semester, _ = currentSemesterOf(db)
	}
	start, end := semesterRangeOf(db, semester)

	collegeName := "全部学院"
	var targetColleges []int
	if collegeID != nil {
		var college model.College
		if err := db.First(&college, *collegeID).Error; err != nil {
			return nil, errors.New("学院不存在")
		}
		collegeName = college.Name
		targetColleges = []int{*collegeID}
	} else if scope != nil {
		targetColleges = scope
	}
	var teacherIDs []int
	if len(targetColleges) > 0 {
		_, teacherIDs = collegeTeacherIDs(db, targetColleges)
	}

	withCourses := teachersWithCourses(db, teacherIDs, semester)
	courseIDs := make([]int, 0, len(withCourses))
	for id := range withCourses {
		courseIDs = append(courseIDs, id)
	}

	total, evaluated, pending, evaluations, _ := taskStatsFor(db, taskStatsInput{
		TeacherIDs: courseIDs, CollegeIDs: targetColleges, ClassStart: start, ClassEnd: end,
	})
	withTasks := distinctTeachersWithTasks(db, courseIDs, targetColleges, start, end)

	coverage := 0.0
	if len(courseIDs) > 0 {
		coverage = round2(float64(withTasks) / float64(len(courseIDs)) * 100)
	}
	evalRate := 0.0
	if total > 0 {
		evalRate = round2(float64(evaluated) / float64(total) * 100)
	}
	return map[string]interface{}{
		"college_id": collegeID, "college_name": collegeName,
		"teacher_count": len(courseIDs),
		"total_tasks":   total, "evaluated_tasks": evaluated, "pending_tasks": pending,
		"total_evaluations": evaluations, "coverage_rate": coverage,
		"teachers_with_tasks": withTasks, "evaluation_rate": evalRate,
		"semester": semester,
	}, nil
}

// ---------- /stats/colleges ----------

// CollegeStatsFilters 学院统计列表筛选
type CollegeStatsFilters struct {
	CollegeIDs     []int
	EvaluatorRoles []string
	Semester       string
	Start, End     *time.Time
	Page, PageSize int
}

// CollegeStatsList 学院评教统计列表（分页，含教师明细）
func (s *Stats) CollegeStatsList(db *gorm.DB, viewer *model.User, f CollegeStatsFilters) ([]map[string]interface{}, int64, string, error) {
	scope := collegeScopeFor(viewer)

	cq := db.Model(&model.College{}).Where("status = 1")
	if scope != nil {
		if len(scope) == 0 {
			return []map[string]interface{}{}, 0, f.Semester, nil
		}
		cq = cq.Where("id IN ?", scope)
	}
	if len(f.CollegeIDs) > 0 {
		cq = cq.Where("id IN ?", f.CollegeIDs)
	}
	var total int64
	cq.Session(&gorm.Session{}).Count(&total)
	var colleges []model.College
	cq.Order("id ASC").Offset((f.Page - 1) * f.PageSize).Limit(f.PageSize).Find(&colleges)

	// 学期/时间范围
	semester := f.Semester
	var start, end *time.Time
	if f.Start != nil || f.End != nil {
		start, end = f.Start, f.End
		if semester == "" {
			if f.Start != nil {
				semester, _ = currentSemesterOf(db)
			} else {
				semester, _ = currentSemesterOf(db)
			}
		}
	} else {
		if semester == "" {
			semester, _ = currentSemesterOf(db)
		}
		start, end = semesterRangeOf(db, semester)
	}

	scoreCodes := scoreDimCodeSet(db)

	// 预取：本页学院的教师、有课教师、任务、评教记录各一次 IN 查询，
	// 之后各学院/教师维度全部用内存映射聚合，避免「每学院 10+ 条、每教师 2 条」的 N+1。
	pageCollegeIDs := make([]int, 0, len(colleges))
	for _, c := range colleges {
		pageCollegeIDs = append(pageCollegeIDs, c.ID)
	}
	usersByCollege := collegeTeacherPairs(db, pageCollegeIDs)
	teacherSet := map[int]bool{}
	allTeacherIDs := make([]int, 0)
	for _, users := range usersByCollege {
		for _, u := range users {
			if !teacherSet[u.ID] {
				teacherSet[u.ID] = true
				allTeacherIDs = append(allTeacherIDs, u.ID)
			}
		}
	}
	withCourses := teachersWithCourses(db, allTeacherIDs, semester)
	// 任务统计口径：is_deleted = 0 + 学期区间（与 taskStatsFor 一致）；
	// 评教记录按记录维度取（含已软删任务下的记录，与记录页、教师统计口径一致）
	tasksByTeacher := tasksByTeacherIDs(db, allTeacherIDs, start, end)
	allTaskIDs := make([]int, 0)
	for _, ts := range tasksByTeacher {
		for _, tk := range ts {
			allTaskIDs = append(allTaskIDs, tk.ID)
		}
	}
	recordsByTask := recordsByTaskIDs(db, allTaskIDs, f.EvaluatorRoles)

	list := make([]map[string]interface{}, 0, len(colleges))
	for _, college := range colleges {
		users := usersByCollege[college.ID]
		courseIDs := make([]int, 0, len(users))
		for _, t := range users {
			if withCourses[t.ID] {
				courseIDs = append(courseIDs, t.ID)
			}
		}

		// 只统计落在本学院（任务授课学院）下的任务，避免同一任务跨学院重复计数
		tasksOfCollege := func(u model.User, includeDeleted bool) []model.EvaluationTask {
			out := []model.EvaluationTask{}
			for _, tk := range tasksByTeacher[u.ID] {
				if !includeDeleted && tk.IsDeleted {
					continue
				}
				c := taskCollegeOf(tk, u.CollegeID)
				if c != nil && *c == college.ID {
					out = append(out, tk)
				}
			}
			return out
		}

		totalT, evaluatedT, pendingT, evals := int64(0), int64(0), int64(0), int64(0)
		withTasks := int64(0)
		evaluatedTIDs := map[int]bool{}
		for _, u := range users {
			for _, tk := range tasksOfCollege(u, false) {
				totalT++
				switch tk.Status {
				case model.TaskStatusEvaluated:
					evaluatedT++
				case model.TaskStatusPending:
					pendingT++
				}
				evaluatedTIDs[u.ID] = true
			}
			for _, tk := range tasksOfCollege(u, true) {
				evals += int64(len(recordsByTask[tk.ID]))
			}
		}
		withTasks = int64(len(evaluatedTIDs))

		// 已评/未评教师名单（旧端仅在导出接口附带；列表输出时由 handler 剔除）
		evaluatedNames := make([]string, 0, len(users))
		unevaluatedNames := make([]string, 0, len(users))
		for _, t := range users {
			if evaluatedTIDs[t.ID] {
				evaluatedNames = append(evaluatedNames, t.Username)
			} else if withCourses[t.ID] {
				unevaluatedNames = append(unevaluatedNames, t.Username)
			}
		}

		// 学院平均分：本学院任务下的记录（含已软删任务；仅作废的记录不计入）
		var recs []model.EvaluationRecord
		for _, u := range users {
			recs = append(recs, recordsOfTasks(tasksOfCollege(u, true), recordsByTask)...)
		}
		avg := recordsAvgScore(recs, scoreCodes)

		coverage := 0.0
		if len(courseIDs) > 0 {
			coverage = round2(float64(withTasks) / float64(len(courseIDs)) * 100)
		}
		evalRate := 0.0
		if totalT > 0 {
			evalRate = round2(float64(evaluatedT) / float64(totalT) * 100)
		}

		// 教师明细（全部教师，标注是否有课）
		details := make([]map[string]interface{}, 0, len(users))
		for _, t := range users {
			tRecs := recordsOfTasks(tasksOfCollege(t, true), recordsByTask)
			tAvg := recordsAvgScore(tRecs, scoreCodes)
			details = append(details, map[string]interface{}{
				"teacher_id": t.ID, "teacher_name": t.Username, "user_no": t.UserNo,
				"total_evaluations": len(tRecs), "average_score": tAvg,
				"has_evaluation": len(tRecs) > 0, "has_courses": withCourses[t.ID],
			})
		}

		list = append(list, map[string]interface{}{
			"college_id": college.ID, "college_name": college.Name,
			"total_teacher_count": len(users), "teacher_count": len(courseIDs),
			"total_tasks": totalT, "evaluated_tasks": evaluatedT, "pending_tasks": pendingT,
			"total_evaluations": evals, "average_score": avg,
			"coverage_rate": coverage, "teachers_with_tasks": withTasks,
			"evaluation_rate": evalRate, "teacher_details": details, "semester": semester,
			"evaluated_teacher_names":   strings.Join(evaluatedNames, ","),
			"unevaluated_teacher_names": strings.Join(unevaluatedNames, ","),
		})
	}
	return list, total, semester, nil
}

// ---------- /stats/campus ----------

// CampusStats 校区评教统计
func (s *Stats) CampusStats(db *gorm.DB, viewer *model.User, campusID *int, start, end *time.Time) (map[string]interface{}, error) {
	// 未指定日期时，默认按当前学期汇总
	if start == nil && end == nil {
		start, end = currentSemesterRange(db)
	}
	scope := collegeScopeFor(viewer)

	cq := db.Model(&model.College{}).Where("status = 1")
	campusName := "全部校区"
	if campusID != nil {
		var campus model.Campus
		if err := db.First(&campus, *campusID).Error; err != nil {
			return nil, errors.New("校区不存在")
		}
		campusName = campus.Name
		cq = cq.Where("campus_id = ?", *campusID)
	}
	if scope != nil {
		if len(scope) == 0 {
			cq = cq.Where("1 = 0")
		} else {
			// 教师角色限定其学院所在校区
			if viewer.HasRole(model.RoleTeacher) && !IsAdminRole(viewer) && !IsSupervisor(viewer) && viewer.CollegeID != nil {
				var college model.College
				if err := db.First(&college, *viewer.CollegeID).Error; err == nil && college.CampusID != nil {
					campusID = college.CampusID
					var campus model.Campus
					if err := db.First(&campus, *college.CampusID).Error; err == nil {
						campusName = campus.Name
					}
					cq = db.Model(&model.College{}).Where("status = 1 AND id = ?", *viewer.CollegeID)
				} else {
					cq = cq.Where("1 = 0")
				}
			} else {
				cq = cq.Where("id IN ?", scope)
			}
		}
	}
	var colleges []model.College
	cq.Find(&colleges)
	cids := make([]int, 0, len(colleges))
	for _, c := range colleges {
		cids = append(cids, c.ID)
	}

	_, teacherIDs := collegeTeacherIDs(db, cids)
	total, evaluated, pending, evaluations, _ := taskStatsFor(db, taskStatsInput{
		TeacherIDs: teacherIDs, CollegeIDs: cids, ClassStart: start, ClassEnd: end,
	})
	evalRate := 0.0
	if total > 0 {
		evalRate = round2(float64(evaluated) / float64(total) * 100)
	}
	return map[string]interface{}{
		"campus_id": campusID, "campus_name": campusName,
		"college_count": len(colleges), "teacher_count": len(teacherIDs),
		"total_tasks": total, "evaluated_tasks": evaluated, "pending_tasks": pending,
		"total_evaluations": evaluations, "evaluation_rate": evalRate,
	}, nil
}

// ---------- /stats/campuses ----------

// CampusStatsList 校区评教统计列表（按校区逐行聚合，对齐 CollegeStatsList 口径：以学期 class_time 区间统计任务）
func (s *Stats) CampusStatsList(db *gorm.DB, viewer *model.User, start, end *time.Time) ([]map[string]interface{}, int64, error) {
	// 未指定日期时，默认按当前学期汇总
	if start == nil && end == nil {
		start, end = currentSemesterRange(db)
	}
	scope := collegeScopeFor(viewer)

	cq := db.Model(&model.Campus{}).Where("status = 1").Order("id ASC")
	if scope != nil {
		if len(scope) == 0 {
			return []map[string]interface{}{}, 0, nil
		}
		cq = cq.Where("id IN (SELECT DISTINCT campus_id FROM college WHERE id IN ? AND status = 1)", scope)
	}
	var campuses []model.Campus
	cq.Find(&campuses)

	semester, _ := currentSemesterOf(db)

	// 学院 -> 校区映射（按调用者范围收敛）
	var allColleges []model.College
	db.Where("status = 1").Find(&allColleges)
	collegesByCampus := map[int][]model.College{}
	allowed := map[int]bool{}
	if scope != nil {
		for _, id := range scope {
			allowed[id] = true
		}
	}
	for _, c := range allColleges {
		if scope != nil && !allowed[c.ID] {
			continue
		}
		if c.CampusID != nil {
			collegesByCampus[*c.CampusID] = append(collegesByCampus[*c.CampusID], c)
		}
	}

	list := make([]map[string]interface{}, 0, len(campuses))
	for _, campus := range campuses {
		cids := make([]int, 0, len(collegesByCampus[campus.ID]))
		for _, c := range collegesByCampus[campus.ID] {
			cids = append(cids, c.ID)
		}
		_, teacherIDs := collegeTeacherIDs(db, cids)
		withCourses := teachersWithCourses(db, teacherIDs, semester)
		courseIDs := make([]int, 0, len(teacherIDs))
		for _, tid := range teacherIDs {
			if withCourses[tid] {
				courseIDs = append(courseIDs, tid)
			}
		}
		total, evaluated, pending, evaluations, _ := taskStatsFor(db, taskStatsInput{
			TeacherIDs: courseIDs, CollegeIDs: cids, ClassStart: start, ClassEnd: end,
		})
		withTasks := distinctTeachersWithTasks(db, courseIDs, cids, start, end)
		coverage := 0.0
		if len(courseIDs) > 0 {
			coverage = round2(float64(withTasks) / float64(len(courseIDs)) * 100)
		}
		evalRate := 0.0
		if total > 0 {
			evalRate = round2(float64(evaluated) / float64(total) * 100)
		}
		list = append(list, map[string]interface{}{
			"campus_id": campus.ID, "campus_name": campus.Name,
			"teacher_count": len(courseIDs),
			"total_tasks":   total, "evaluated_tasks": evaluated, "pending_tasks": pending,
			"total_evaluations": evaluations, "coverage_rate": coverage,
			"evaluation_rate": evalRate,
		})
	}
	return list, int64(len(campuses)), nil
}

// ---------- /stats/college-teachers/{college_id} ----------

// CollegeTeacherDetails 指定学院教师评教详情
func (s *Stats) CollegeTeacherDetails(db *gorm.DB, viewer *model.User, collegeID int) (map[string]interface{}, error) {
	scope := collegeScopeFor(viewer)
	if scope != nil {
		allowed := false
		for _, id := range scope {
			if id == collegeID {
				allowed = true
				break
			}
		}
		if !allowed {
			return nil, errors.New("无权访问该学院数据")
		}
	}
	var college model.College
	if err := db.Where("status = 1").First(&college, collegeID).Error; err != nil {
		return nil, errors.New("学院不存在")
	}

	users, ids := collegeTeacherIDs(db, []int{collegeID})
	semester, _ := currentSemesterOf(db)
	withCourses := teachersWithCourses(db, ids, semester)
	scoreCodes := scoreDimCodeSet(db)

	// 预取：本学院教师的任务、被评记录、评出记录计数各一次查询
	// （记录按记录维度取，含已软删任务下的记录；任务计数用生效任务）
	tasksByTeacher := tasksByTeacherIDs(db, ids, nil, nil)
	allTaskIDs := make([]int, 0)
	for _, ts := range tasksByTeacher {
		for _, tk := range ts {
			allTaskIDs = append(allTaskIDs, tk.ID)
		}
	}
	recordsByTask := recordsByTaskIDs(db, allTaskIDs, nil)
	givenCounts := map[int]int64{}
	if len(ids) > 0 {
		var rows []struct {
			EvaluatorID int
			Cnt         int64
		}
		db.Model(&model.EvaluationRecord{}).
			Select("evaluator_id, COUNT(*) AS cnt").
			Where("evaluator_id IN ? AND submit_time IS NOT NULL AND is_deleted = 0", ids).
			Group("evaluator_id").Scan(&rows)
		for _, r := range rows {
			givenCounts[r.EvaluatorID] = r.Cnt
		}
	}

	details := make([]map[string]interface{}, 0, len(users))
	for _, t := range users {
		// 只统计本学院（任务授课学院）下的被评记录
		teacherTasks := filterTasksByCollege(tasksByTeacher[t.ID], t.CollegeID, []int{collegeID})
		received := recordsOfTasks(teacherTasks, recordsByTask)
		avg := recordsAvgScore(received, scoreCodes)
		details = append(details, map[string]interface{}{
			"teacher_id": t.ID, "teacher_name": t.Username, "user_no": t.UserNo,
			"be_evaluated_count": len(received), "evaluate_count": givenCounts[t.ID],
			"average_score": avg, "has_evaluation": len(received) > 0,
			"has_courses": withCourses[t.ID],
		})
	}
	return map[string]interface{}{
		"college_id": collegeID, "college_name": college.Name,
		"teacher_count": len(users), "teacher_details": details,
	}, nil
}

// ---------- /stats/supervisors ----------

// PersonStatsFilters 督导/评教人统计筛选
type PersonStatsFilters struct {
	CollegeIDs     []int
	Keyword        string
	Start, End     *time.Time
	Page, PageSize int
}

// supervisorCond 督导角色条件
const supervisorRolesIn = "('supervisor','school_supervisor','college_supervisor')"

// SupervisorStats 督导评教统计列表（分页）
func (s *Stats) SupervisorStats(db *gorm.DB, viewer *model.User, f PersonStatsFilters) ([]map[string]interface{}, int64, error) {
	// 未指定日期时，默认按当前学期汇总
	if f.Start == nil && f.End == nil {
		f.Start, f.End = currentSemesterRange(db)
	}
	scope := collegeScopeFor(viewer)

	q := db.Model(&model.User{}).Where("user.status = 1 AND (user.role IN " + supervisorRolesIn +
		" OR EXISTS (SELECT 1 FROM user_role ur WHERE ur.user_id = user.id AND ur.role IN " + supervisorRolesIn + "))")
	if scope != nil {
		if len(scope) == 0 {
			return []map[string]interface{}{}, 0, nil
		}
		q = q.Where("(user.college_id IN ? OR EXISTS (SELECT 1 FROM user_college uc WHERE uc.user_id = user.id AND uc.college_id IN ?))",
			scope, scope)
	}
	if len(f.CollegeIDs) > 0 {
		q = q.Where("(user.college_id IN ? OR EXISTS (SELECT 1 FROM user_college uc WHERE uc.user_id = user.id AND uc.college_id IN ?))",
			f.CollegeIDs, f.CollegeIDs)
	}
	if f.Keyword != "" {
		q = q.Where("user.username LIKE ?", "%"+f.Keyword+"%")
	}

	var total int64
	if err := q.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var supervisors []model.User
	err := q.Session(&gorm.Session{}).
		Preload("College").
		Order("user.id ASC").
		Offset((f.Page - 1) * f.PageSize).Limit(f.PageSize).Find(&supervisors).Error
	if err != nil {
		return nil, 0, err
	}

	scoreCodes := scoreDimCodeSet(db)

	// 预取：本页督导的评教记录一次查回（JOIN 任务同时取回 teacher_id），
	// 替代「每督导 1 条 + 每条记录 1 条」的 N+1
	pageIDs := make([]int, 0, len(supervisors))
	for i := range supervisors {
		pageIDs = append(pageIDs, supervisors[i].ID)
	}
	recsByPerson := map[int][]recordWithTaskTeacher{}
	if len(pageIDs) > 0 {
		rq := db.Model(&model.EvaluationRecord{}).
			Joins("JOIN evaluation_task t ON t.id = evaluation_record.task_id").
			Select("evaluation_record.*, t.teacher_id AS task_teacher_id").
			Where("evaluator_id IN ? AND evaluation_record.is_deleted = 0", pageIDs)
		if f.Start != nil {
			rq = rq.Where("t.class_time >= ?", *f.Start)
		}
		if f.End != nil {
			rq = rq.Where("t.class_time < ?", *f.End)
		}
		var rows []recordWithTaskTeacher
		rq.Find(&rows)
		recsByPerson = groupRecordsByEvaluator(rows)
	}

	out := make([]map[string]interface{}, 0, len(supervisors))
	for i := range supervisors {
		sp := &supervisors[i]
		rows := recsByPerson[sp.ID]
		recs := make([]model.EvaluationRecord, 0, len(rows))
		teachers := map[int]bool{}
		var last *model.LocalTime
		for _, r := range rows {
			recs = append(recs, r.EvaluationRecord)
			teachers[r.TaskTeacherID] = true
			if r.SubmitTime != nil && (last == nil || r.SubmitTime.ToTime().After(last.ToTime())) {
				last = r.SubmitTime
			}
		}
		var collegeName interface{}
		if sp.College != nil {
			collegeName = sp.College.Name
		}
		var lastStr interface{}
		if last != nil {
			lastStr = last.ToTime().Format("2006-01-02 15:04:05")
		}
		out = append(out, map[string]interface{}{
			"supervisor_id": sp.ID, "supervisor_name": sp.Username, "user_no": sp.UserNo,
			"college_name": collegeName, "total_evaluations": len(recs),
			"average_score":           recordsAvgScore(recs, scoreCodes),
			"evaluated_teacher_count": len(teachers), "last_evaluation_time": lastStr,
		})
	}
	return out, total, nil
}

// ---------- /stats/evaluators ----------

// EvaluatorStats 评教人统计列表（分页）
func (s *Stats) EvaluatorStats(db *gorm.DB, viewer *model.User, f PersonStatsFilters, evaluatorRoles []string) ([]map[string]interface{}, int64, error) {
	// 未指定日期时，默认按当前学期汇总
	if f.Start == nil && f.End == nil {
		f.Start, f.End = currentSemesterRange(db)
	}
	scope := collegeScopeFor(viewer)

	// 有提交记录的评教人 ID（按范围过滤）
	idq := db.Table("evaluation_record AS r").
		Joins("JOIN evaluation_task t ON t.id = r.task_id").
		Where("r.is_deleted = 0")
	if scope != nil {
		if len(scope) == 0 {
			return []map[string]interface{}{}, 0, nil
		}
		idq = idq.Where(TaskCollegeExpr("t")+" IN ?", scope)
	}
	if f.Start != nil {
		idq = idq.Where("t.class_time >= ?", *f.Start)
	}
	if f.End != nil {
		idq = idq.Where("t.class_time < ?", *f.End)
	}
	if len(evaluatorRoles) > 0 {
		idq = idq.Where("r.evaluator_role IN ?", evaluatorRoles)
	}
	var evaluatorIDs []int
	idq.Distinct().Pluck("r.evaluator_id", &evaluatorIDs)
	if len(evaluatorIDs) == 0 {
		return []map[string]interface{}{}, 0, nil
	}

	uq := db.Where("status = 1 AND id IN ?", evaluatorIDs)
	if len(f.CollegeIDs) > 0 {
		uq = uq.Where("college_id IN ?", f.CollegeIDs)
	}
	if f.Keyword != "" {
		uq = uq.Where("username LIKE ?", "%"+f.Keyword+"%")
	}
	var total int64
	uq.Session(&gorm.Session{}).Count(&total)
	var evaluators []model.User
	uq.Preload("College").Order("id ASC").
		Offset((f.Page - 1) * f.PageSize).Limit(f.PageSize).Find(&evaluators)

	scoreCodes := scoreDimCodeSet(db)

	// 预取：本页评教人的记录一次查回（JOIN 任务同时取回 teacher_id），替代逐人+逐条查询
	pageIDs := make([]int, 0, len(evaluators))
	for i := range evaluators {
		pageIDs = append(pageIDs, evaluators[i].ID)
	}
	recsByPerson := map[int][]recordWithTaskTeacher{}
	if len(pageIDs) > 0 {
		rq := db.Model(&model.EvaluationRecord{}).
			Joins("JOIN evaluation_task t ON t.id = evaluation_record.task_id").
			Select("evaluation_record.*, t.teacher_id AS task_teacher_id").
			Where("evaluator_id IN ? AND evaluation_record.is_deleted = 0", pageIDs)
		if scope != nil {
			rq = rq.Where(TaskCollegeExpr("t")+" IN ?", scope)
		}
		if f.Start != nil {
			rq = rq.Where("t.class_time >= ?", *f.Start)
		}
		if f.End != nil {
			rq = rq.Where("t.class_time < ?", *f.End)
		}
		if len(evaluatorRoles) > 0 {
			rq = rq.Where("evaluation_record.evaluator_role IN ?", evaluatorRoles)
		}
		var rows []recordWithTaskTeacher
		rq.Order("evaluation_record.submit_time DESC").Find(&rows)
		recsByPerson = groupRecordsByEvaluator(rows)
	}

	out := make([]map[string]interface{}, 0, len(evaluators))
	for i := range evaluators {
		ev := &evaluators[i]
		rows := recsByPerson[ev.ID]
		recs := make([]model.EvaluationRecord, 0, len(rows))
		teachers := map[int]bool{}
		for _, r := range rows {
			recs = append(recs, r.EvaluationRecord)
			teachers[r.TaskTeacherID] = true
		}
		if len(recs) == 0 {
			continue
		}
		var collegeName interface{}
		if ev.College != nil {
			collegeName = ev.College.Name
		}
		out = append(out, map[string]interface{}{
			"evaluator_id": ev.ID, "evaluator_name": ev.Username, "user_no": ev.UserNo,
			"evaluator_role": model.RoleName(recs[0].EvaluatorRole),
			"college_name":   collegeName, "total_evaluations": len(recs),
			"average_score":           recordsAvgScore(recs, scoreCodes),
			"evaluated_teacher_count": len(teachers),
		})
	}
	return out, total, nil
}

// ---------- /stats/unteached-teachers ----------

// UnteachedTeachers 未被听课教师列表（指定日期区间内无评教任务；未指定日期默认按当前学期）
func (s *Stats) UnteachedTeachers(db *gorm.DB, viewer *model.User, collegeID *int, start, end *time.Time, page, pageSize int) ([]map[string]interface{}, int64, error) {
	// 日期必须成对（与 handler 校验契约一致）：只传一端视为非法参数，直接拒绝而非吞掉兜底。
	if (start == nil) != (end == nil) {
		return nil, 0, errors.New("start_date 与 end_date 必须同时提供或同时省略")
	}
	if start == nil {
		start, end = currentSemesterRange(db)
		if start == nil || end == nil {
			return nil, 0, errors.New("学期配置无法解析，无法确定统计区间")
		}
	}
	scope := collegeScopeFor(viewer)
	target := collegeID
	if target != nil && scope != nil {
		allowed := false
		for _, id := range scope {
			if id == *target {
				allowed = true
				break
			}
		}
		if !allowed {
			return nil, 0, errors.New("无权访问该学院数据")
		}
	} else if target == nil && scope != nil {
		if len(scope) == 0 {
			return nil, 0, errors.New("您没有管理的学院")
		}
		if len(scope) > 1 {
			return nil, 0, errors.New("您有多个学院权限，请指定 college_id 参数")
		}
		target = &scope[0]
	}

	notExists := "NOT EXISTS (SELECT 1 FROM evaluation_task t WHERE t.teacher_id = user.id AND t.class_time >= ? AND t.class_time < ?"
	args := []interface{}{*start, *end}
	if target != nil {
		notExists += " AND " + TaskCollegeExpr("t") + " = ?"
		args = append(args, *target)
	}
	notExists += ")"
	q := db.Model(&model.User{}).Where("status = 1 AND "+teacherCondAlias("user")+" AND "+notExists, args...)
	if target != nil {
		q = whereTeacherCollegeIn(q, "user", []int{*target})
	} else if scope != nil {
		q = whereTeacherCollegeIn(q, "user", scope)
	}

	var total int64
	if err := q.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var users []model.User
	err := q.Preload("College").Preload("ResearchRoom").
		Order("id ASC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&users).Error
	if err != nil {
		return nil, 0, err
	}

	list := make([]map[string]interface{}, 0, len(users))
	for _, t := range users {
		var collegeName, roomName interface{}
		if t.College != nil {
			collegeName = t.College.Name
		}
		if t.ResearchRoom != nil {
			roomName = t.ResearchRoom.Name
		}
		var createTime interface{}
		if t.CreateTime != nil {
			createTime = t.CreateTime.ToTime().Format("2006-01-02 15:04:05")
		}
		list = append(list, map[string]interface{}{
			"id": t.ID, "user_no": t.UserNo, "username": t.Username,
			"college_id": t.CollegeID, "college_name": collegeName,
			"research_room_id": t.ResearchRoomID, "research_room_name": roomName,
			"status": t.Status, "create_time": createTime,
		})
	}
	return list, total, nil
}

// ftimePtr 时间指针格式化
func ftimePtr(t *model.LocalTime) interface{} {
	if t == nil {
		return nil
	}
	return t.ToTime().Format("2006-01-02 15:04:05")
}

// ---------- /stats/evaluation-records ----------

// RecordStatsFilters 评教记录统计筛选
type RecordStatsFilters struct {
	CollegeIDs     []int
	TeacherID      *int
	EvaluatorID    *int
	Keyword        string
	EvaluatorRoles []string
	Start, End     *time.Time
	Page, PageSize int
}

// studentCountIndex 课表学生人数索引：当前学期课表与明细各一次 IN 查询，
// 供列表逐条查「教师+课程名 -> 学生人数」，替代每条记录 4 次查询的 N+1。
// 明细在构建时按「同一堂课」合并（合班一班一行 -> 一条，人数累加）。
type studentCountIndex struct {
	schedulesByTeacher map[int][]model.CourseSchedule
	mergedBySchedule   map[int][]map[string]interface{}
}

// buildStudentCountIndex 按教师 ID 集合预取当前学期课表
func buildStudentCountIndex(db *gorm.DB, teacherIDs []int) *studentCountIndex {
	idx := &studentCountIndex{
		schedulesByTeacher: map[int][]model.CourseSchedule{},
		mergedBySchedule:   map[int][]map[string]interface{}{},
	}
	if len(teacherIDs) == 0 {
		return idx
	}
	var sem model.SemesterConfig
	if err := db.Where("is_current = 1").First(&sem).Error; err != nil {
		return idx
	}
	var schedules []model.CourseSchedule
	// 与原 First(&schedule) 一致：同教师多条课表时取 id 最小的一条
	db.Where("teacher_id IN ? AND semester = ? AND is_current = 1", teacherIDs, sem.Semester).
		Order("id ASC").Find(&schedules)
	scheduleIDs := make([]int, 0, len(schedules))
	for _, sc := range schedules {
		if sc.TeacherID == nil {
			continue
		}
		idx.schedulesByTeacher[*sc.TeacherID] = append(idx.schedulesByTeacher[*sc.TeacherID], sc)
		scheduleIDs = append(scheduleIDs, sc.ID)
	}
	if len(scheduleIDs) == 0 {
		return idx
	}
	var details []model.CourseScheduleDetail
	db.Where("schedule_id IN ?", scheduleIDs).Order("id ASC").Find(&details)
	bySchedule := map[int][]model.CourseScheduleDetail{}
	for _, d := range details {
		bySchedule[d.ScheduleID] = append(bySchedule[d.ScheduleID], d)
	}
	for sid, ds := range bySchedule {
		idx.mergedBySchedule[sid] = mergeScheduleDetails(ds)
	}
	return idx
}

// lookup 查学生人数（先模糊匹配课程名）。匹配不上时返回 false，
// 不再回退该教师课表首条明细——那可能是另一门课，宁可在导出中留空也不臆造人数。
// 同课程多开课次/合班拆行时按任务上课时间定位到对应「堂次」（合并后的人数即该堂应到）。
func (idx *studentCountIndex) lookup(teacherID int, courseName string, classTime *model.LocalTime) (int, bool) {
	if idx == nil || teacherID == 0 || courseName == "" {
		return 0, false
	}
	schedules := idx.schedulesByTeacher[teacherID]
	if len(schedules) == 0 {
		return 0, false
	}
	var candidates []map[string]interface{}
	for _, it := range idx.mergedBySchedule[schedules[0].ID] {
		cn, _ := it["course_name"].(string)
		if cn == courseName || strings.Contains(cn, courseName) || strings.Contains(courseName, cn) {
			candidates = append(candidates, it)
		}
	}
	matched := PickDetailForClassTime(candidates, classTime)
	if matched == nil {
		return 0, false
	}
	cnt, ok := matched["student_count"].(*int)
	if !ok || cnt == nil {
		return 0, false
	}
	return *cnt, true
}

// taskStudentCount 导出取「应到人数」：优先任务快照（与提交页/详情一致），
// 快照缺失才回退现查课表。合班课程在课表里会拆成多条单班明细，
// 按课程名取首条只会拿到一个班的人数，导致实到÷应到虚高。
func taskStudentCount(task *model.EvaluationTask, idx *studentCountIndex) (int, bool) {
	if len(task.ScheduleSnapshot) > 0 {
		var snap struct {
			StudentCount *int `json:"student_count"`
		}
		if err := json.Unmarshal(task.ScheduleSnapshot, &snap); err == nil &&
			snap.StudentCount != nil && *snap.StudentCount > 0 {
			return *snap.StudentCount, true
		}
	}
	return idx.lookup(task.TeacherID, task.CourseName, task.ClassTime)
}

// textValue 取文本维度作答（缺失或空返回空串）
func textValue(values map[string]interface{}, code string) string {
	if v, ok := values[code]; ok && v != nil {
		return fmt.Sprint(v)
	}
	return ""
}

// EvaluationRecordsStats 评教记录合并统计（分页）
func (s *Stats) EvaluationRecordsStats(db *gorm.DB, viewer *model.User, f RecordStatsFilters) ([]map[string]interface{}, int64, error) {
	// 未指定日期时，默认按当前学期汇总
	if f.Start == nil && f.End == nil {
		f.Start, f.End = currentSemesterRange(db)
	}
	scope := collegeScopeFor(viewer)
	isPureTeacher := viewer.HasRole(model.RoleTeacher) && !IsAdminRole(viewer) && !IsSupervisor(viewer)

	q := db.Table("evaluation_record AS r").
		Joins("JOIN evaluation_task t ON t.id = r.task_id").
		Joins("JOIN `user` u ON u.id = t.teacher_id").
		Where("r.is_deleted = 0")
	if isPureTeacher {
		q = q.Where("(t.teacher_id = ? OR r.evaluator_id = ?)", viewer.ID, viewer.ID)
	} else if CanViewOthersEvaluation(db, viewer) {
		// 系统管理员/被分配"查看他人评教详情"权限的角色：按学院数据范围
		if scope != nil {
			if len(scope) == 0 {
				return []map[string]interface{}{}, 0, nil
			}
			q = q.Where(TaskCollegeExpr("t")+" IN ?", scope)
		}
	} else {
		// 未被分配查看权限（含督导）：仅自己评的 + 评给自己的
		q = q.Where("(t.teacher_id = ? OR r.evaluator_id = ?)", viewer.ID, viewer.ID)
	}
	if len(f.CollegeIDs) > 0 {
		q = q.Where(TaskCollegeExpr("t")+" IN ?", f.CollegeIDs)
	}
	if f.TeacherID != nil {
		q = q.Where("t.teacher_id = ?", *f.TeacherID)
	}
	if f.EvaluatorID != nil {
		q = q.Where("r.evaluator_id = ?", *f.EvaluatorID)
	}
	if f.Keyword != "" {
		kw := "%" + f.Keyword + "%"
		q = q.Where("u.username LIKE ? OR t.course_name LIKE ?", kw, kw)
	}
	if len(f.EvaluatorRoles) > 0 {
		q = q.Where("r.evaluator_role IN ?", f.EvaluatorRoles)
	}
	if f.Start != nil {
		q = q.Where("t.class_time >= ?", *f.Start)
	}
	if f.End != nil {
		q = q.Where("t.class_time < ?", *f.End)
	}

	var total int64
	if err := q.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var recs []model.EvaluationRecord
	if err := q.Session(&gorm.Session{}).
		Select("r.*").
		Order("t.class_time DESC").
		Offset((f.Page - 1) * f.PageSize).Limit(f.PageSize).
		Scan(&recs).Error; err != nil {
		return nil, 0, err
	}

	// 批量装配关联数据
	taskIDs := map[int]bool{}
	for _, r := range recs {
		taskIDs[r.TaskID] = true
	}
	var tasks []model.EvaluationTask
	db.Where("id IN ?", keysOf(taskIDs)).Find(&tasks)
	taskMap := map[int]model.EvaluationTask{}
	teacherIDs := map[int]bool{}
	for _, t := range tasks {
		taskMap[t.ID] = t
		teacherIDs[t.TeacherID] = true
	}
	var users []model.User
	db.Preload("College").Where("id IN ?", keysOf(teacherIDs)).Find(&users)
	userMap := map[int]model.User{}
	for _, u := range users {
		userMap[u.ID] = u
	}
	taskColleges := TaskCollegeMap(db, tasks)
	campusIDs := map[int]bool{}
	for _, info := range taskColleges {
		if info.CourseCollege != nil && info.CourseCollege.CampusID != nil {
			campusIDs[*info.CourseCollege.CampusID] = true
		}
	}
	campusNames := map[int]string{}
	if len(campusIDs) > 0 {
		var campuses []model.Campus
		db.Where("id IN ?", keysOf(campusIDs)).Find(&campuses)
		for _, cp := range campuses {
			campusNames[cp.ID] = cp.Name
		}
	}

	// score 维度满分映射
	var dims []model.EvaluationDimension
	db.Where("status = 1 AND field_type = ?", model.FieldScore).Find(&dims)
	maxScoreOf := map[string]float64{}
	for _, d := range dims {
		var cfg struct {
			MaxScore float64 `json:"max_score"`
		}
		_ = json.Unmarshal(d.FieldConfig, &cfg)
		if cfg.MaxScore == 0 {
			cfg.MaxScore = 100
		}
		maxScoreOf[d.Code] = cfg.MaxScore
	}

	// 学生人数索引：一次预取，替代每条记录 4 次查询
	studentIdx := buildStudentCountIndex(db, keysOf(teacherIDs))

	list := make([]map[string]interface{}, 0, len(recs))
	viewAll := CanViewOthersEvaluation(db, viewer)
	for i := range recs {
		r := &recs[i]
		task := taskMap[r.TaskID]
		teacher := userMap[task.TeacherID]

		// 评教人姓名脱敏
		canSee := viewAll
		if !canSee && IsSupervisor(viewer) {
			canSee = r.EvaluatorID != nil && *r.EvaluatorID == viewer.ID
		}
		if !canSee && viewer.HasRole(model.RoleTeacher) {
			canSee = !r.IsAnonymous
		}
		if !canSee && r.EvaluatorID != nil && *r.EvaluatorID == viewer.ID {
			canSee = true
		}
		evaluatorName := interface{}(nil)
		if canSee {
			evaluatorName = r.EvaluatorName
		} else if r.IsAnonymous {
			evaluatorName = "匿名"
		}

		// 总分与满分：明细行按原始作答汇总——0 分作答照常计入 total_score，
		// 未作答/非数值维度不计入（也不按满分补齐），因此明细行不会出现「0 分被隐藏」的情况。
		// 注意与 recordsAvgScore 的口径差异：那里跳过整条合计为 0 的记录（对齐旧端平均分算法）。
		var values map[string]interface{}
		if len(r.DimensionValues) > 0 {
			_ = json.Unmarshal(r.DimensionValues, &values)
		}
		totalScore, maxTotal := 0.0, 0.0
		for code, v := range values {
			if max, ok := maxScoreOf[code]; ok {
				if fv, isNum := toFloat(v); isNum {
					totalScore += fv
					maxTotal += max
				}
			}
		}

		collegeName := interface{}(nil)
		campusName := ""
		if info, ok := taskColleges[task.ID]; ok && info.CourseCollege != nil {
			collegeName = info.CourseCollege.Name
			if info.CourseCollege.CampusID != nil {
				campusName = campusNames[*info.CourseCollege.CampusID]
			}
		}

		studentCount, hasStudents := taskStudentCount(&task, studentIdx)
		// 出勤率：优先用记录里存的值（评教人填写的为准），历史记录缺该键时按「实到 ÷ 应到」现算
		attendanceRate := attendanceRateOf(values, studentCount, hasStudents)
		// 出勤人数：直接取作答里的实到人数。不再由出勤率反算——出勤率缺失时会把两列一起拖空
		attendanceCount := interface{}("")
		if actual, ok := toFloat(values["actual_count"]); ok && actual >= 0 {
			attendanceCount = int(actual + 0.5)
		}

		classTime := interface{}(nil)
		if task.ClassTime != nil {
			classTime = task.ClassTime.ToTime().Format("2006-01-02 15:04:05")
		}
		listenContent := textValue(values, "listening_content")
		opinion := textValue(values, "TEI")
		list = append(list, map[string]interface{}{
			"record_id": r.ID, "teacher_name": teacher.Username, "teacher_user_no": teacher.UserNo,
			"course_name": task.CourseName, "class_time": classTime, "classroom": task.Classroom,
			"college_name": collegeName, "campus_name": campusName,
			"student_count": func() interface{} {
				if hasStudents {
					return studentCount
				}
				return ""
			}(), "attendance_count": attendanceCount,
			"evaluator_name":    evaluatorName,
			"evaluator_role":    model.RoleName(r.EvaluatorRole),
			"listening_content": listenContent, "attendance_rate": attendanceRate,
			"TEI":         opinion,
			"total_score": totalScore, "max_total_score": maxTotal,
			"submit_time": ftimePtr(r.SubmitTime),
		})
	}
	return list, total, nil
}

// attendanceRateOf 评教记录批量导出用的出勤率取值。
//
// 口径：记录里已存 attendance_rate（评教人填写/移动端自动算出）且数值在 0-100 内时以它为准，
// 不被现算覆盖；缺失或越界（旧端/人工/脏数据写出的 >100、<0）时按「实到 ÷ 应到 × 100」现算，
// 保留 1 位小数——历史记录与 PC/督导端提交的记录往往没有该键，只看记录里存的值会让整列恒空。
// 应到人数优先取作答里的 expected_count，回退到任务快照/课表推算的上课人数。
// 实到或应到缺失（或应到为 0）时返回空串，导出留空——不臆造 0%。
func attendanceRateOf(values map[string]interface{}, scheduleStudentCount int, hasScheduleStudents bool) interface{} {
	if v, ok := values["attendance_rate"]; ok && v != nil && v != "" {
		if f, isNum := toFloat(v); !isNum || (f >= 0 && f <= 100) {
			return v
		}
		// 数值越界视为脏数据：不原样输出，继续走下面的实到÷应到重算；算不出来则留空。
	}
	actual, ok := toFloat(values["actual_count"])
	if !ok || actual < 0 {
		return ""
	}
	expected := 0.0
	hasExpected := false
	if v, ok := toFloat(values["expected_count"]); ok && v > 0 {
		expected, hasExpected = v, true
	} else if hasScheduleStudents && scheduleStudentCount > 0 {
		expected, hasExpected = float64(scheduleStudentCount), true
	}
	if !hasExpected {
		return ""
	}
	rate := math.Round(actual/expected*1000) / 10
	// 业务口径出勤率不超过 100%：应到人数异常偏小（脏数据/历史快照错误）时封顶，避免报表出现 120% 之类数值
	if rate > 100 {
		rate = 100
	}
	return rate
}

// ---------- /stats/teacher-evaluation-summary ----------

// SummaryFilters 教师评教汇总筛选
type SummaryFilters struct {
	CollegeIDs      []int
	CampusID        *int
	ResearchRoomIDs []int
	Keyword         string
	EvaluatorRoles  []string
	Start, End      *time.Time
	HasCourses      *bool
	SortBy          string
	SortOrder       string
	Page, PageSize  int
}

// TeacherEvaluationSummary 教师评教汇总（分页 + 排序）
func (s *Stats) TeacherEvaluationSummary(db *gorm.DB, viewer *model.User, f SummaryFilters) ([]map[string]interface{}, int64, error) {
	// 未指定日期时，默认按当前学期汇总
	if f.Start == nil && f.End == nil {
		f.Start, f.End = currentSemesterRange(db)
	}
	scope := collegeScopeFor(viewer)
	semester, _ := currentSemesterOf(db)

	uq := db.Model(&model.User{}).Where("status = 1")
	var effectiveCollegeFilter []int
	if viewer.HasRole(model.RoleTeacher) && !IsAdminRole(viewer) && !IsSupervisor(viewer) {
		uq = uq.Where("id = ?", viewer.ID)
	} else if scope != nil {
		if len(scope) == 0 {
			return []map[string]interface{}{}, 0, nil
		}
		uq = whereTeacherCollegeIn(uq, "user", scope)
		effectiveCollegeFilter = scope
	}
	if len(f.CollegeIDs) > 0 {
		ids := f.CollegeIDs
		if scope != nil {
			ids = intersectIDs(ids, scope)
			if len(ids) == 0 {
				return []map[string]interface{}{}, 0, nil
			}
		}
		uq = whereTeacherCollegeIn(uq, "user", ids)
		effectiveCollegeFilter = ids
	}
	if f.CampusID != nil {
		var campusCollegeIDs []int
		db.Model(&model.College{}).Where("campus_id = ? AND status = 1", *f.CampusID).Pluck("id", &campusCollegeIDs)
		if scope != nil {
			campusCollegeIDs = intersectIDs(campusCollegeIDs, scope)
		}
		uq = whereTeacherCollegeIn(uq, "user", campusCollegeIDs)
		effectiveCollegeFilter = campusCollegeIDs
	}
	if len(f.ResearchRoomIDs) > 0 {
		uq = uq.Where("research_room_id IN ?", f.ResearchRoomIDs)
	}
	if f.Keyword != "" {
		uq = uq.Where("username LIKE ?", "%"+f.Keyword+"%")
	}
	if len(f.EvaluatorRoles) > 0 {
		uq = uq.Where("(role IN ? OR id IN (SELECT user_id FROM user_role WHERE role IN ?))",
			f.EvaluatorRoles, f.EvaluatorRoles)
	}

	// 是否有课筛选
	var allCandidates []model.User
	uq.Session(&gorm.Session{}).Preload("College").Preload("TeachingColleges.College").Find(&allCandidates)
	idsOf := func(us []model.User) []int {
		out := make([]int, 0, len(us))
		for _, u := range us {
			out = append(out, u.ID)
		}
		return out
	}
	if f.HasCourses != nil {
		with := teachersWithCourses(db, idsOf(allCandidates), semester)
		var filtered []model.User
		for _, u := range allCandidates {
			if with[u.ID] == *f.HasCourses {
				filtered = append(filtered, u)
			}
		}
		allCandidates = filtered
	}
	total := int64(len(allCandidates))

	start := (f.Page - 1) * f.PageSize
	if start > len(allCandidates) {
		start = len(allCandidates)
	}
	end := start + f.PageSize
	if end > len(allCandidates) {
		end = len(allCandidates)
	}
	users := allCandidates[start:end]
	userIDs := idsOf(users)
	withCourses := teachersWithCourses(db, userIDs, semester)
	scoreCodes := scoreDimCodeSet(db)

	// 角色映射
	rolesMap := map[int][]string{}
	if len(userIDs) > 0 {
		var urs []model.UserRole
		db.Where("user_id IN ?", userIDs).Find(&urs)
		for _, ur := range urs {
			rolesMap[ur.UserID] = append(rolesMap[ur.UserID], ur.Role)
		}
	}

	applyTime := func(q *gorm.DB) *gorm.DB {
		if f.Start != nil {
			q = q.Where("t.class_time >= ?", *f.Start)
		}
		if f.End != nil {
			q = q.Where("t.class_time < ?", *f.End)
		}
		return q
	}

	// 批量取评出的记录
	givenBy := map[int][]model.EvaluationRecord{}
	if len(userIDs) > 0 {
		gq := db.Table("evaluation_record AS r").
			Joins("JOIN evaluation_task t ON t.id = r.task_id").
			Where("r.evaluator_id IN ? AND r.is_deleted = 0", userIDs)
		gq = applyTime(gq)
		if len(f.EvaluatorRoles) > 0 {
			gq = gq.Where("r.evaluator_role IN ?", f.EvaluatorRoles)
		}
		var given []model.EvaluationRecord
		gq.Select("r.*").Scan(&given)
		for _, r := range given {
			if r.EvaluatorID != nil {
				givenBy[*r.EvaluatorID] = append(givenBy[*r.EvaluatorID], r)
			}
		}
	}

	// 任务集合（任务维度统计：仅未软删任务，用于任务数/已评/待评）
	tasksBy := map[int][]model.EvaluationTask{}
	if len(userIDs) > 0 {
		var tasks []model.EvaluationTask
		tq := db.Where("teacher_id IN ? AND is_deleted = 0", userIDs)
		if effectiveCollegeFilter != nil {
			tq = tq.Where(TaskCollegeExpr("evaluation_task")+" IN ?", effectiveCollegeFilter)
		}
		tq.Find(&tasks)
		for _, t := range tasks {
			tasksBy[t.TeacherID] = append(tasksBy[t.TeacherID], t)
		}
	}
	// 「收到的评教」按记录维度统计：任务被软删不影响其名下记录（记录是既成评教事实），
	// 故任务映射不过滤 is_deleted，只按记录自身有效状态统计。
	receivedBy := map[int][]model.EvaluationRecord{}
	if len(userIDs) > 0 {
		taskTeacher := map[int]int{}
		var allTasks []model.EvaluationTask
		atq := db.Select("id, teacher_id, teacher_college_id, course_college_id").Where("teacher_id IN ?", userIDs)
		if effectiveCollegeFilter != nil {
			atq = atq.Where(TaskCollegeExpr("evaluation_task")+" IN ?", effectiveCollegeFilter)
		}
		atq.Find(&allTasks)
		for _, t := range allTasks {
			taskTeacher[t.ID] = t.TeacherID
		}
		if len(taskTeacher) > 0 {
			rq := db.Table("evaluation_record AS r").
				Joins("JOIN evaluation_task t ON t.id = r.task_id").
				Where("t.teacher_id IN ? AND r.is_deleted = 0", userIDs)
			if effectiveCollegeFilter != nil {
				rq = rq.Where(TaskCollegeExpr("t")+" IN ?", effectiveCollegeFilter)
			}
			rq = applyTime(rq)
			if len(f.EvaluatorRoles) > 0 {
				rq = rq.Where("r.evaluator_role IN ?", f.EvaluatorRoles)
			}
			var recs []model.EvaluationRecord
			rq.Select("r.*").Scan(&recs)
			for _, r := range recs {
				if tid, ok := taskTeacher[r.TaskID]; ok {
					receivedBy[tid] = append(receivedBy[tid], r)
				}
			}
		}
	}

	// 任务的 teacher_id 映射（用于 given 统计）
	givenTaskTeacher := map[int]int{}
	{
		gTaskIDs := map[int]bool{}
		for _, recs := range givenBy {
			for _, r := range recs {
				gTaskIDs[r.TaskID] = true
			}
		}
		if len(gTaskIDs) > 0 {
			var tasks []model.EvaluationTask
			db.Select("id, teacher_id").Where("id IN ?", keysOf(gTaskIDs)).Scan(&tasks)
			for _, t := range tasks {
				givenTaskTeacher[t.ID] = t.TeacherID
			}
		}
	}

	result := make([]map[string]interface{}, 0, len(users))
	for _, u := range users {
		roles := rolesMap[u.ID]
		if len(roles) == 0 && u.Role != "" {
			roles = []string{u.Role}
		}
		roleNames := make([]string, 0, len(roles))
		for _, r := range roles {
			roleNames = append(roleNames, model.RoleName(r))
		}

		given := givenBy[u.ID]
		givenTeachers := map[int]bool{}
		var givenLatest *model.LocalTime
		for _, r := range given {
			if tid, ok := givenTaskTeacher[r.TaskID]; ok {
				givenTeachers[tid] = true
			}
			if r.SubmitTime != nil && (givenLatest == nil || r.SubmitTime.ToTime().After(givenLatest.ToTime())) {
				givenLatest = r.SubmitTime
			}
		}

		uTasks := tasksBy[u.ID]
		received := receivedBy[u.ID]
		receivedEvals := map[int]bool{}
		var receivedLatest *model.LocalTime
		for _, r := range received {
			if r.EvaluatorID != nil {
				receivedEvals[*r.EvaluatorID] = true
			}
			if r.SubmitTime != nil && (receivedLatest == nil || r.SubmitTime.ToTime().After(receivedLatest.ToTime())) {
				receivedLatest = r.SubmitTime
			}
		}

		evaluated, pending := 0, 0
		for _, t := range uTasks {
			switch t.Status {
			case model.TaskStatusEvaluated:
				evaluated++
			case model.TaskStatusPending:
				pending++
			}
		}
		evalRate := 0.0
		if len(uTasks) > 0 {
			evalRate = round2(float64(evaluated) / float64(len(uTasks)) * 100)
		}

		var collegeName interface{}
		if u.College != nil {
			collegeName = u.College.Name
		}
		teachingNames := make([]string, 0, len(u.TeachingColleges))
		for _, tc := range u.TeachingColleges {
			if tc.College != nil {
				teachingNames = append(teachingNames, tc.College.Name)
			}
		}
		var givenLatestI, receivedLatestI interface{}
		if givenLatest != nil {
			givenLatestI = givenLatest // LocalTime 序列化为 isoformat（对齐旧端 datetime 输出）
		}
		if receivedLatest != nil {
			receivedLatestI = receivedLatest
		}
		result = append(result, map[string]interface{}{
			"teacher_id": u.ID, "teacher_name": u.Username, "user_no": u.UserNo,
			"college_name": collegeName, "teaching_college_names": teachingNames,
			"role": u.Role, "role_name": model.RoleName(u.Role),
			"roles": roles, "role_names": roleNames, "has_courses": withCourses[u.ID],
			"given_count": len(given), "given_avg_score": recordsAvgScore(given, scoreCodes),
			"given_teacher_count": len(givenTeachers), "given_latest_time": givenLatestI,
			"received_count": len(received), "received_avg_score": recordsAvgScore(received, scoreCodes),
			"received_evaluator_count": len(receivedEvals), "received_latest_time": receivedLatestI,
			"total_tasks": len(uTasks), "evaluated_tasks": evaluated, "pending_tasks": pending,
			"evaluation_rate": evalRate,
		})
	}

	// 排序（数值优先，空值排后）
	if f.SortBy != "" {
		desc := f.SortOrder != "asc"
		sort.SliceStable(result, func(i, j int) bool {
			vi, vj := result[i][f.SortBy], result[j][f.SortBy]
			fi, oki := numOf(vi)
			fj, okj := numOf(vj)
			switch {
			case !oki && !okj:
				return false
			case !oki:
				return false
			case !okj:
				return true
			}
			if desc {
				return fi > fj
			}
			return fi < fj
		})
	}
	return result, total, nil
}

// numOf 接口数据转数值
func numOf(v interface{}) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case *float64:
		if n == nil {
			return 0, false
		}
		return *n, true
	}
	return 0, false
}
