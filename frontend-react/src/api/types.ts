// 通用响应与分页类型
export interface ApiResponse<T = unknown> {
  code: number
  message: string
  data: T
}

export interface PageData<T> {
  list: T[]
  total: number
  page: number
  page_size: number
}

export interface PageParams {
  page?: number
  page_size?: number
}

// ===== 认证 =====
export interface UserInfo {
  id: number
  user_no: string
  username: string
  role: string
  role_name?: string
  roles: string[]
  // 后端 /auth/login、/auth/refresh、/auth/me 返回的显式权限码清单（角色表权限并集）。
  // 旧版本 localStorage 会话可能没有该字段，缺失时前端按角色兜底。
  permissions?: string[]
  user_roles?: { role: string; role_name: string; assign_time?: string }[]
  college_id: number | null
  college_name: string | null
  research_room_id: number | null
  research_room_name: string | null
  supervisor_college_count?: number
  supervisor_research_room_count?: number
  supervisor_colleges?: unknown[]
  /** 授课学院（人事学院之外的授课关系） */
  teaching_colleges?: TeachingCollegeInfo[]
  teaching_college_names?: string[]
  status: number
  must_change_password?: boolean
  last_login_time: string | null
  create_time?: string
  update_time?: string
}

/** 教师授课学院关系 */
export interface TeachingCollegeInfo {
  college_id: number
  college_name: string
  college_code?: string
  source?: 'manual' | 'jwxt' | string
  join_time?: string | null
}

export interface LoginResult {
  access_token: string
  token_type: string
  user: UserInfo
}

// ===== 组织架构 =====
export interface Campus {
  id: number
  name: string
  sort_order: number
  status: number
  college_count?: number
  create_time?: string
}

export interface College {
  id: number
  code: string
  name: string
  campus_id: number | null
  campus_name?: string | null
  sort_order: number
  status: number
  research_room_count?: number
  user_count?: number
  create_time?: string
}

export interface ResearchRoom {
  id: number
  name: string
  college_id: number
  college_name?: string | null
  status: number
  user_count?: number
  create_time?: string
}

// ===== 用户 =====
export interface User extends UserInfo {
  password?: string
}

export interface RoleInfo {
  id: number
  name: string
  code: string
  description?: string
  level?: number
  permissions?: string[]
  data_scope?: 'all' | 'college' | 'self'
  is_system: number
  status: number
  user_count?: number
  // 该角色是否可由当前登录用户分配（服务端按可分配角色口径返回）；
  // 无 role:manage 的调用者不会返回 permissions/data_scope/level 等配置字段
  assignable?: boolean
}

export interface PermissionGroup {
  group: string
  permissions: { code: string; name: string }[]
}

// ===== 评教维度 =====
export interface DimensionGroup {
  id: number
  code: string
  name: string
  /** 所属评价模板：common=通用 / theory=理论课 / practice=实践教学 */
  template_code?: string
  sort_order: number
  status: number
  dimension_count?: number
}

export type FieldType =
  | 'score'
  | 'single_choice'
  | 'multiple_choice'
  | 'text'
  | 'number'
  | 'date'
  | 'datetime'
  | 'rich_text'
  | 'image'
  | 'file'

export interface Dimension {
  id: number
  group_id: number | null
  group_name?: string | null
  /** 所属分组的评价模板（common/theory/practice） */
  template_code?: string | null
  code: string
  name: string
  field_type: FieldType
  field_type_name?: string
  field_config: Record<string, unknown>
  description?: string
  sort_order: number
  is_required: boolean
  status: number
}

// ===== 评教任务 =====
export interface Task {
  id: number
  teacher_id: number
  teacher_name: string
  teacher_college_id?: number | null
  teacher_college_name?: string | null
  /** 任务授课/开课学院（评教展示与统计口径） */
  course_college_id?: number | null
  course_college_name?: string | null
  /** 被评教师可选授课学院（主学院 + 授课学院），供编辑任务时选择 */
  teacher_teaching_colleges?: { college_id: number; college_name: string }[]
  course_name: string
  /** 评价模板：theory=理论课 / practice=实践教学 */
  template_code?: string
  class_time: string | null
  classroom: string | null
  status: number
  status_name?: string
  evaluation_count?: number
  has_supervisor_eval?: boolean
  /** 同课评教汇总：同学期同教师同课程（跨任务）是否已有督导评教；字段缺省=无法统计（任务无学期归属或汇总查询降级），非「未评」 */
  course_supervisor_evaluated?: boolean
  /** 同课评教汇总：同学期同教师同课程（跨任务）按评教人去重的评教人数；字段缺省=无法统计，非 0 */
  course_evaluator_count?: number
  /** 任务参与人数（含创建人） */
  participant_count?: number
  /** 单个任务参与人数上限 */
  max_participants?: number
  /** 当前登录用户是否已加入该任务 */
  joined?: boolean
  /** 当前登录用户是否对该任务有暂存草稿 */
  has_draft?: boolean
  create_by?: number
  create_by_name?: string
  create_time?: string
  /** 任务是否已被软删除（仅「已删除」视图或具恢复权限时返回） */
  is_deleted?: boolean
  /** 加入待评时固化的课表信息快照（上课时间/教室/班级/应到人数/周次） */
  schedule?: EvalScheduleInfo
}

// ===== 评教记录 =====
export interface EvaluationRecord {
  id: number
  task_id: number
  teacher_id: number
  teacher_name: string
  course_name: string
  class_time?: string | null
  classroom?: string | null
  /** 被评教师所属学院（口径：被评教师主学院，与任务可见范围、统计报表一致） */
  college_id?: number | null
  college_name?: string | null
  evaluator_id: number
  evaluator_name: string
  evaluator_role?: string
  evaluator_role_name?: string
  dimension_values: Record<string, unknown>
  /** 新 Go 后端：维度 schema（用于前端组装分组明细） */
  dimension_groups?: DimensionSchemaGroup[]
  /** 旧 Python 后端：已组装的维度明细 */
  dimension_details?: EvaluationDimDetail[]
  total_score?: number
  max_total_score?: number
  is_anonymous: boolean
  listening_content?: string
  attendance_rate?: string
  submit_time: string
  files?: EvaluationFile[]
  /** 详情返回的课表信息（提交时展示的那份：上课时间/教室/班级/应到人数/周次） */
  schedule?: EvalScheduleInfo
  /** 详情返回：该课堂下有效评教数（编辑课堂信息时的影响范围提示） */
  evaluation_count?: number
  /** 是否已作废（软删除）：仅「已作废」视图（deleted=1）下为 true */
  is_deleted?: boolean
  /** 当前用户是否可恢复本条（服务端按 evaluation:restore / restore_own 与归属计算，匿名记录脱敏后前端无法自判） */
  can_restore?: boolean
}

/** 评教记录详情中的课表信息（对齐提交页展示） */
export interface EvalScheduleInfo {
  class_time_text?: string | null
  classroom?: string | null
  class_info?: string | null
  student_count?: number | null
  week_pattern?: string | null
}

/** 新 Go 后端 /evaluations/:id 返回的维度 schema 组 */
export interface DimensionSchemaGroup {
  id?: number
  name?: string
  group_name?: string
  group_code?: string
  max_score?: number
  dimensions?: {
    code: string
    name: string
    field_type?: string
    group_name?: string
    field_config?: Record<string, unknown>
    is_required?: boolean
    max_score?: number
    [key: string]: unknown
  }[]
}

/** 旧 Python 后端 dimension_details 项 */
export interface EvaluationDimDetail {
  code?: string
  name?: string
  group_code?: string
  group_name?: string
  group_id?: number
  field_type?: string
  value?: unknown
  display_value?: string
  score?: number
  max_score?: number
}

export interface EvaluationFile {
  filename: string
  url: string
  dim_code?: string
}

// ===== 课表 =====
export interface SemesterConfig {
  id: number
  semester: string
  start_date: string
  /** 每学期周数，未配置/默认 20 */
  weeks?: number
  is_current: boolean
}

/** /stats/current-semester 返回的当前学期信息（含按配置周数推算的结束日） */
export interface SemesterInfo {
  semester: string
  start_date: string
  end_date: string
}

export interface CourseItem {
  id?: number
  schedule_id?: number
  course_name: string
  course_nature?: string | null
  teacher_id?: number
  teacher_name?: string
  week_day: number | string
  section: string
  classroom?: string
  week_pattern?: string
  class_info?: string
  student_count?: number | string | null
  college_name?: string
}

/** /course-schedules/teacher/:id 与 /my-schedule 的响应（对齐后端 scheduleDetailPayload） */
export interface TeacherSchedule {
  id: number
  teacher_id: number
  teacher_name: string
  semester: string
  version: number
  student_count: number | null
  is_current: boolean
  crawl_time: string
  change_summary: string | null
  details: CourseItem[]
}

// ===== 统计 =====
export interface OverviewStats {
  users: { total: number; teachers: number; supervisors: number }
  organization: { campuses: number; colleges: number }
  tasks: { total: number; evaluated: number; pending: number; evaluation_rate: number }
  evaluations: { total: number }
}

export interface TeacherStat {
  teacher_id: number
  teacher_name: string
  college_name?: string | null
  teaching_college_names?: string[]
  total_tasks: number
  evaluated_tasks: number
  pending_tasks: number
  total_evaluations: number
  average_score?: number
  evaluation_rate?: number
}

export interface CollegeStat {
  college_id: number
  college_name: string
  teacher_count: number
  total_tasks: number
  evaluated_tasks: number
  pending_tasks: number
  total_evaluations: number
  evaluation_rate?: number
}

export interface SupervisorStat {
  supervisor_id: number
  supervisor_name: string
  user_no?: string
  college_name?: string | null
  total_evaluations: number
  average_score?: number
}

export interface TeacherEvaluationSummary {
  teacher_id: number
  teacher_name: string
  user_no?: string
  college_name?: string | null
  teaching_college_names?: string[]
  role_names?: string[]
  given_count?: number
  given_avg_score?: number
  received_count?: number
  received_avg_score?: number
  task_count?: number
  evaluation_rate?: number
  has_courses?: boolean
}

export interface SyncResult {
  total?: number
  new?: number
  updated?: number
  colleges_added?: number
  rooms_added?: number
  errors?: number
  semester?: string
  version?: number
  stats?: Record<string, unknown>
  [key: string]: unknown
}
