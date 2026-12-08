import { useEffect, useMemo, useState } from 'react'
import dayjs from 'dayjs'
import { useQuery, useInfiniteQuery, useQueryClient } from '@tanstack/react-query'
import {
  NavBar,
  Button,
  Popup,
  Toast,
  SearchBar,
  List,
  ErrorBlock,
  Dialog,
  InfiniteScroll,
  Selector,
} from 'antd-mobile'
import { SetOutline } from 'antd-mobile-icons'
import { scheduleApi } from '@/api/modules/schedule'
import { taskApi } from '@/api/modules/tasks'
import {
  TEMPLATE_OPTIONS,
  templateLabel,
  inferTemplateForCourse,
  type TemplateCode,
} from '@/constants/templates'
import { useAuthStore } from '@/stores/auth'
import {
  WEEK_DAYS,
  TIME_SLOTS,
  formatSemester,
  isCourseInWeek,
  parseWeekPattern,
  defaultSemesterStart,
  currentWeekOf,
  getDateForWeekAndDay,
  formatSectionText,
} from '@/utils/format'
import type { CourseItem, EvalScheduleInfo, SemesterConfig, TeacherSchedule, User, Task } from '@/api/types'
import { useDebounce } from '@/hooks/useDebounce'
import './schedule.css'

/** 把课表中的一门课固化为「课表信息快照」（加入待评时随任务落库），详情/导出据此展示 */
function buildScheduleSnapshot(course: CourseItem, week: number): EvalScheduleInfo {
  const weekDay = WEEK_DAYS[Number(course.week_day) - 1] || ''
  const sec = formatSectionText(course.section)
  const classTimeText = [weekDay, sec].filter(Boolean).join(' ') || undefined
  return {
    class_time_text: classTimeText,
    classroom: course.classroom || undefined,
    class_info: course.class_info || undefined,
    student_count: course.student_count != null ? Number(course.student_count) : undefined,
    // 周次收敛到"添加进待评时所在的那一周"，如第 1 周添加 → "第1周"，而非整段 "1-8周"
    week_pattern: narrowToWeek(course.week_pattern, week),
  }
}

/** 把周次范围收敛到当前教学周（如 "1-8周" + 第1周 → "第1周"）；无法识别时保留原值 */
function narrowToWeek(pattern: string | null | undefined, week: number): string | undefined {
  if (!pattern) return undefined
  const set = parseWeekPattern(pattern)
  if (set === null) return pattern // 全周/单双周等无法确定具体周，保留原表达
  if (set.includes(week)) return `第${week}周`
  return pattern // 理论不会发生（cellCourses 已按当前周过滤），兜底保留原值
}

export default function Schedule() {
  const qc = useQueryClient()
  const user = useAuthStore((s) => s.user)
  const hasPermission = useAuthStore((s) => s.hasPermission)
  // 能查看他人课表：管理员（user:view）、督导（schedule:view + 督导角色），
  // 或具备查看本学院教师课表权限（schedule:view_college，普通教师）；否则仅本人课表
  const SUPERVISOR_ROLES = ['supervisor', 'school_supervisor', 'college_supervisor']
  const isSupervisor = (user?.roles || []).some((r) => SUPERVISOR_ROLES.includes(r))
  const canViewOthers =
    hasPermission('user:view') ||
    (hasPermission('schedule:view') && isSupervisor) ||
    hasPermission('schedule:view_college')
  const userId = user?.id

  // 学期
  const { data: configs } = useQuery({
    queryKey: ['semester-configs'],
    queryFn: () => scheduleApi.semesterConfigs(),
  })
  const { data: currentSemester } = useQuery({
    queryKey: ['semester-current'],
    queryFn: () => scheduleApi.currentSemester(),
  })
  const configList: SemesterConfig[] = configs || []
  const currentSemesterCode =
    currentSemester?.semester || configList.find((c) => c.is_current)?.semester
  // 当前学期置顶，避免加载瞬间下拉显示排在最前的未来学期
  const allSemesterOptions = Array.from(new Set(configList.map((c) => c.semester)))
    .sort()
    .reverse()
  const semesterOptions =
    currentSemesterCode && allSemesterOptions.includes(currentSemesterCode)
      ? [currentSemesterCode, ...allSemesterOptions.filter((s) => s !== currentSemesterCode)]
      : allSemesterOptions
  const [semester, setSemester] = useState<string | undefined>(undefined)
  useEffect(() => {
    // 默认取管理员配置的当前学期（/semester-configs/current），无配置才回退最新已配置学期
    if (!semester && (currentSemesterCode || semesterOptions[0])) {
      setSemester(currentSemesterCode || semesterOptions[0])
    }
  }, [currentSemesterCode, semesterOptions, semester])

  // 教师选择（管理员/督导/具备查看本学院教师课表权限者可弹层选教师查看课表）
  const [selectedTeacher, setSelectedTeacher] = useState<{ id: number; name: string } | null>(null)
  const [pickerOpen, setPickerOpen] = useState(false)

  // 课表数据：默认加载自己的课表；选了教师后再加载该教师的课表
  const targetTeacherId = selectedTeacher?.id ?? userId
  const { data: scheduleData, isLoading } = useQuery({
    queryKey: ['schedule', 'mobile', targetTeacherId, semester],
    queryFn: () =>
      selectedTeacher
        ? scheduleApi.byTeacher(selectedTeacher.id, semester)
        : scheduleApi.mySchedule(semester),
    enabled: !!semester && (selectedTeacher != null || userId != null),
  })

  // 起始日：API → localStorage → 默认值
  const lsKey = `schedule_semester_start_${semester}`
  const [startDate, setStartDate] = useState<string | null>(null)
  const [dateOpen, setDateOpen] = useState(false)
  const { data: semCfg } = useQuery({
    queryKey: ['semester-config', semester],
    queryFn: () => scheduleApi.semesterConfig(semester!),
    enabled: !!semester,
  })
  /** 学期总周数：按配置，未配置默认 20 */
  const semesterWeeks = semCfg?.weeks || 20
  useEffect(() => {
    if (!semester) return
    const fromLs = localStorage.getItem(lsKey)
    if (fromLs) {
      setStartDate(fromLs)
    } else if (semCfg && typeof semCfg === 'object' && 'start_date' in semCfg && (semCfg as { start_date?: string }).start_date) {
      setStartDate((semCfg as { start_date: string }).start_date)
    } else {
      setStartDate(defaultSemesterStart(semester))
    }
  }, [semester, semCfg, lsKey])

  const currentWeek = useMemo(
    () => (startDate ? currentWeekOf(startDate, semesterWeeks) : 1),
    [startDate, semesterWeeks]
  )
  const [selectedWeek, setSelectedWeek] = useState<number | null>(null)
  const week = selectedWeek ?? currentWeek

  // 建任务防重复：本地刚加入的记录 + 服务器任务回显（按 课程名+日期+起始节次时间 匹配）
  const [joinedIds, setJoinedIds] = useState<Set<string>>(new Set())
  const [detailCell, setDetailCell] = useState<{ weekDay: number; slotIdx: number } | null>(null)
  // 新建任务前的模板选择弹窗（已有任务直接加入，模板由任务决定）
  const [joinPrompt, setJoinPrompt] = useState<{
    key: string
    courseName: string
    payload: Parameters<typeof taskApi.joinOrCreate>[0]
  } | null>(null)
  const [joinTemplate, setJoinTemplate] = useState<TemplateCode>('theory')

  // 该教师已有的任务（全部状态，前端过滤已取消），用于回显参与人数与「我是否已加入」
  const addedTeacherId = targetTeacherId ?? userId
  const { data: addedTasksData } = useQuery({
    queryKey: ['mobile-tasks', 'schedule-added', addedTeacherId],
    queryFn: () =>
      taskApi.list({ page: 1, page_size: 100, teacher_id: addedTeacherId }),
    enabled: !!addedTeacherId,
  })

  // 任务键 → 任务（同课名同日期同起始时间视为同一任务）
  const taskByKey = useMemo(() => {
    const m = new Map<string, Task>()
    for (const t of addedTasksData?.list || []) {
      if (!t.class_time || t.status === 3) continue
      m.set(`${t.course_name}|${dayjs(t.class_time).format('YYYY-MM-DD HH:mm')}`, t)
    }
    return m
  }, [addedTasksData])

  // 当前用户已加入的任务键
  const addedSet = useMemo(() => {
    const s = new Set<string>(joinedIds)
    for (const [key, t] of taskByKey) {
      if (t.joined) s.add(key)
    }
    return s
  }, [joinedIds, taskByKey])

  // 课程任务键：包含具体上课日期 + 该节次的起始时间，不同节次/不同周键即不同
  const courseTaskKey = (course: CourseItem, weekNum: number, slotIdx = 0): string => {
    if (!startDate) return `${course.course_name}|w${weekNum}-d${course.week_day}-s${slotIdx}`
    const date = getDateForWeekAndDay(startDate, weekNum, Number(course.week_day))
    const startTime = TIME_SLOTS[slotIdx]?.time.split('-')[0] || '08:30'
    return `${course.course_name}|${date.format('YYYY-MM-DD')} ${startTime}`
  }

  const details: CourseItem[] = scheduleData?.details || []

  // 单元格课程：week_day 匹配 + 节次交集 + 周次模式
  const cellCourses = (weekDay: number, slotIdx: number): CourseItem[] => {
    const firstSection = slotIdx * 2 + 1
    const sections = [firstSection, firstSection + 1]
    return details.filter((d) => {
      if (Number(d.week_day) !== weekDay) return false
      const nums: number[] = []
      const re = /(\d{2})/g
      let m: RegExpExecArray | null
      while ((m = re.exec(String(d.section ?? '')))) nums.push(Number(m[1]))
      if (!nums.some((n) => sections.includes(n))) return false
      return isCourseInWeek(d.week_pattern as string, week, semesterWeeks)
    })
  }

  const todayWeekDay = new Date().getDay() === 0 ? 7 : new Date().getDay()

  // 任务按钮状态：已加入 / 已满员 / 可超员 / 可加入
  const joinButtonState = (key: string) => {
    const task = taskByKey.get(key)
    const joined = addedSet.has(key)
    const count = task?.participant_count ?? 0
    const max = task?.max_participants ?? 4
    const full = count >= max
    const canForce = hasPermission('task:join_force')
    let text = '加入待评任务'
    if (joined) text = `已加入（${count}/${max}）`
    else if (full && !canForce) text = `已满员（${count}/${max}）`
    else if (full) text = `超员加入（${count}/${max}）`
    else if (task) text = `加入待评任务（已有 ${count}/${max} 人）`
    return { task, joined, count, max, full, canForce, text, disabled: joined || (full && !canForce) }
  }

  const doJoin = async (key: string, payload: Parameters<typeof taskApi.joinOrCreate>[0]) => {
    try {
      const res = await taskApi.joinOrCreate(payload)
      setJoinedIds((prev) => new Set(prev).add(key))
      qc.invalidateQueries({ queryKey: ['mobile-tasks'] })
      Toast.show({
        content: res.over_limit
          ? `已超员加入，当前 ${res.participant_count}/${res.max_participants} 人`
          : `已加入，当前 ${res.participant_count}/${res.max_participants} 人`,
        icon: 'success',
      })
    } catch (e) {
      Toast.show({ content: e instanceof Error ? e.message : '加入失败', icon: 'fail' })
    }
  }

  const addToTasks = async (course: CourseItem) => {
    const slotIdx = detailCell?.slotIdx ?? 0
    const key = courseTaskKey(course, week, slotIdx)
    if (addedSet.has(key)) return
    let teacherId: number | undefined
    if (selectedTeacher) teacherId = selectedTeacher.id
    else if (!canViewOthers && userId != null) teacherId = userId
    else if (scheduleData?.teacher_id) teacherId = scheduleData.teacher_id
    if (!teacherId) {
      Toast.show({ content: '无法获取教师信息', icon: 'fail' })
      return
    }
    const date = startDate
      ? getDateForWeekAndDay(startDate, week, Number(course.week_day))
      : null
    const startTime = TIME_SLOTS[slotIdx]?.time.split('-')[0] || '08:30'
    const classTime = date ? `${date.format('YYYY-MM-DD')} ${startTime}:00` : undefined
    const payload = {
      teacher_id: teacherId,
      course_name: course.course_name,
      course_nature: course.course_nature || undefined,
      classroom: course.classroom || undefined,
      class_time: classTime,
      // 加入待评时固化课表信息（周次收敛到当前添加周/班级/应到人数/上课时间），详情/导出直接读这份快照
      schedule: buildScheduleSnapshot(course, week),
    }
    const state = joinButtonState(key)
    if (!state.task) {
      // 新建任务：先让评教人确认/选择模板（课程性质优先，其次课程名关键词）
      setJoinTemplate(inferTemplateForCourse(course))
      setJoinPrompt({ key, courseName: course.course_name, payload })
      return
    }
    // 已有任务：明确提示已有多少人加入；满员时持超员权限才可继续
    Dialog.confirm({
      title: '加入评教任务',
      content: (
        <div>
          <div>
            {state.full
              ? `该任务已满（${state.count}/${state.max} 人），您将以超员权限加入，确认？`
              : `该任务已有 ${state.count} 人加入（上限 ${state.max} 人），确认加入？`}
          </div>
          <div style={{ marginTop: 6, color: '#666', fontSize: 12 }}>
            任务模板：{templateLabel(state.task.template_code)}
          </div>
        </div>
      ),
      confirmText: state.full ? '超员加入' : '加入',
      cancelText: '取消',
      onConfirm: async () => {
        await doJoin(key, payload)
      },
    })
  }

  return (
    <div>
      <NavBar
        backArrow={false}
        right={
          <Button
            size="small"
            fill="none"
            onClick={() => {
              if (canViewOthers) setPickerOpen(true)
            }}
          >
            {selectedTeacher ? `教师：${selectedTeacher.name}` : canViewOthers ? '选择教师' : ''}
          </Button>
        }
      >
        我的课表
      </NavBar>

      {/* 学期筛选 */}
      <div style={{ display: 'flex', gap: 8, padding: '8px 12px', flexWrap: 'wrap', alignItems: 'center' }}>
        <select
          value={semester || ''}
          onChange={(e) => {
            setSemester(e.target.value)
            setSelectedWeek(null)
            setStartDate(null)
          }}
          style={selectStyle}
        >
          {semesterOptions.map((s) => (
            <option key={s} value={s}>
              {formatSemester(s)}
            </option>
          ))}
        </select>
        <Button
          size="small"
          color="primary"
          fill="outline"
          onClick={() => {
            if (!semester) return
            // 刷新课表
            qc.invalidateQueries({ queryKey: ['schedule', 'mobile'] })
            Toast.show({ content: '已刷新' })
          }}
        >
          查询课表
        </Button>
      </div>

      {/* 信息行：教师名 + 起始日 + 设置 */}
      {scheduleData && scheduleData.id > 0 && (
        <div
          style={{
            display: 'flex',
            alignItems: 'center',
            gap: 8,
            padding: '4px 12px',
            fontSize: 13,
          }}
        >
          <strong>{scheduleData.teacher_name || selectedTeacher?.name || '我的课表'}</strong>
          {startDate && (
            <span style={{ color: '#666' }}>
              起始日：{dayjs(startDate).format('YYYY年M月D日')}
            </span>
          )}
          <SetOutline
            style={{ color: '#104186' }}
            onClick={() => setDateOpen(true)}
          />
        </div>
      )}

      {/* 周次横向 Tab（按学期配置周数） */}
      <div style={{ display: 'flex', gap: 6, overflowX: 'auto', padding: '8px 12px' }}>
        {Array.from({ length: semesterWeeks }, (_, i) => i + 1).map((w) => {
          const isActive = w === week
          const isCurrent = w === currentWeek
          return (
            <Button
              key={w}
              size="small"
              color="primary"
              fill={isActive ? 'solid' : isCurrent ? 'outline' : 'none'}
              style={{
                flexShrink: 0,
                minWidth: 40,
                ...(isActive ? {} : isCurrent ? { color: '#104186' } : { color: '#999' }),
              }}
              onClick={() => setSelectedWeek(w)}
            >
              第{w}周
            </Button>
          )
        })}
      </div>

      {/* 网格课表 */}
      {isLoading ? (
        <div style={{ textAlign: 'center', padding: 40, color: '#999' }}>加载中...</div>
      ) : !scheduleData || scheduleData.id === 0 || details.length === 0 ? (
        <ErrorBlock status="empty" title="暂无课表数据" description="" />
      ) : (
        <div style={{ padding: '0 8px' }}>
          <table className="mobile-grid">
            <thead>
              <tr>
                <th>节次</th>
                {WEEK_DAYS.map((d, i) => (
                  <th key={d} className={todayWeekDay === i + 1 ? 'today' : ''}>
                    {d}
                    {startDate && (
                      <div style={{ fontSize: 10, fontWeight: 400 }}>
                        {getDateForWeekAndDay(startDate, week, i + 1).format('M/D')}
                      </div>
                    )}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {TIME_SLOTS.map((slot, slotIdx) => (
                <tr key={slot.label}>
                  <td className="slot-label">
                    <div>{slot.label}</div>
                    <div style={{ fontSize: 9, color: '#999' }}>{slot.time}</div>
                  </td>
                  {WEEK_DAYS.map((_, dayIdx) => {
                    const weekDay = dayIdx + 1
                    const courses = cellCourses(weekDay, slotIdx)
                    return (
                      <td
                        key={dayIdx}
                        className={todayWeekDay === weekDay ? 'today' : ''}
                        onClick={() => {
                          if (courses.length === 0) {
                            Toast.show({ content: '该时段暂无课程' })
                            return
                          }
                          setDetailCell({ weekDay, slotIdx })
                        }}
                      >
                        {courses.length > 0 ? (
                          <div className="course-cell">
                            <div className="course-name">{courses[0].course_name}</div>
                            {courses[0].classroom && (
                              <div className="course-room">{courses[0].classroom}</div>
                            )}
                            {courses.length > 1 && (
                              <div className="course-more">+{courses.length - 1}</div>
                            )}
                          </div>
                        ) : (
                          <span style={{ color: '#ddd' }}>-</span>
                        )}
                      </td>
                    )
                  })}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      {/* 课程详情弹窗 */}
      <Popup
        visible={!!detailCell}
        onMaskClick={() => setDetailCell(null)}
        bodyStyle={{
          borderTopLeftRadius: 8,
          borderTopRightRadius: 8,
          maxHeight: '60vh',
          overflowY: 'auto',
        }}
      >
        {detailCell && (
          <div style={{ padding: 16 }}>
            <div style={{ fontWeight: 600, marginBottom: 12 }}>
              第{week}周 周{WEEK_DAYS[detailCell.weekDay - 1]}{' '}
              {formatSectionText(
                String(detailCell.slotIdx * 2 + 1).padStart(2, '0') +
                  String(detailCell.slotIdx * 2 + 2).padStart(2, '0')
              )}
            </div>
            {cellCourses(detailCell.weekDay, detailCell.slotIdx).map((c) => {
              const key = courseTaskKey(c, week, detailCell.slotIdx)
              const js = joinButtonState(key)
              return (
                <div key={key} className="course-detail-card">
                  <div style={{ fontWeight: 600, marginBottom: 6 }}>{c.course_name}</div>
                  {c.course_nature && <div>课程性质：{c.course_nature}</div>}
                  {c.class_info && <div>班级：{c.class_info}</div>}
                  {c.student_count != null && <div>应到人数：{c.student_count}人</div>}
                  {c.classroom && <div>教室：{c.classroom}</div>}
                  {c.week_pattern && <div>周次：{c.week_pattern}</div>}
                  <div>节次：{formatSectionText(c.section as string)}</div>
                  <Button
                    block
                    size="small"
                    color={js.full && js.canForce ? 'warning' : 'primary'}
                    style={{ marginTop: 8 }}
                    disabled={js.disabled}
                    onClick={() => addToTasks(c)}
                  >
                    {js.text}
                  </Button>
                </div>
              )
            })}
          </div>
        )}
      </Popup>

      {/* 新建任务：选择评价模板 */}
      <Popup
        visible={!!joinPrompt}
        onMaskClick={() => setJoinPrompt(null)}
        bodyStyle={{ borderTopLeftRadius: 8, borderTopRightRadius: 8 }}
      >
        {joinPrompt && (
          <div style={{ padding: 16 }}>
            <div style={{ fontWeight: 600, fontSize: 16, marginBottom: 4 }}>加入待评任务</div>
            <div style={{ color: '#666', fontSize: 13, marginBottom: 14 }}>
              {joinPrompt.courseName}
            </div>
            <div style={{ fontWeight: 600, marginBottom: 8 }}>评价模板</div>
            <Selector
              options={TEMPLATE_OPTIONS}
              value={[joinTemplate]}
              onChange={(v) => {
                if (v[0]) setJoinTemplate(v[0] as TemplateCode)
              }}
            />
            <Button
              block
              color="primary"
              style={{ marginTop: 18 }}
              onClick={async () => {
                const p = joinPrompt
                setJoinPrompt(null)
                await doJoin(p.key, { ...p.payload, template_code: joinTemplate })
              }}
            >
              确认加入
            </Button>
          </div>
        )}
      </Popup>

      {/* 起始日设置弹窗 */}
      <Dialog
        visible={dateOpen}
        title="设置学期起始日"
        content={
          <input
            type="date"
            value={startDate || ''}
            onChange={(e) => setStartDate(e.target.value)}
            style={{ width: '100%', padding: 8, border: '1px solid #ddd', borderRadius: 6 }}
          />
        }
        actions={[
          [
            { key: 'cancel', text: '取消', onClick: () => setDateOpen(false) },
            {
              key: 'ok',
              text: '确定',
              bold: true,
              onClick: () => {
                if (semester && startDate) {
                  localStorage.setItem(lsKey, startDate)
                  setSelectedWeek(null)
                }
                setDateOpen(false)
              },
            },
          ],
        ]}
        onClose={() => setDateOpen(false)}
      />

      {/* 教师选择弹层 */}
      <TeacherPicker
        visible={pickerOpen}
        onClose={() => setPickerOpen(false)}
        onPick={(t) => {
          setSelectedTeacher({ id: t.id, name: t.username })
          setPickerOpen(false)
          setSelectedWeek(null)
          setJoinedIds(new Set())
        }}
      />
    </div>
  )
}

/* ═══ 教师选择弹层：学院/教研室筛选 + 防抖搜索 + 滚动自动分页加载 ═══ */
function TeacherPicker({
  visible,
  onClose,
  onPick,
}: {
  visible: boolean
  onClose: () => void
  onPick: (t: User) => void
}) {
  const [collegeId, setCollegeId] = useState<number | undefined>()
  const [roomId, setRoomId] = useState<number | undefined>()
  const [keyword, setKeyword] = useState('')
  const debouncedKeyword = useDebounce(keyword, 300)

  // 每次打开重置搜索词，保持列表原始顺序方便继续选择
  useEffect(() => {
    if (visible) setKeyword('')
  }, [visible])

  const { data: scope } = useQuery({
    queryKey: ['teacher-scope'],
    queryFn: () => scheduleApi.teacherScope(),
    enabled: visible,
  })
  const colleges = scope?.colleges || []
  const rooms = useMemo(
    () => (scope?.rooms || []).filter((r) => !collegeId || r.college_id === collegeId),
    [scope, collegeId]
  )

  const {
    data,
    fetchNextPage,
    hasNextPage,
    isFetching,
    isLoading,
  } = useInfiniteQuery({
    queryKey: ['picker-teachers', collegeId, roomId, debouncedKeyword || undefined],
    queryFn: ({ pageParam }) =>
      scheduleApi.teachers({
        page: pageParam,
        page_size: 50,
        keyword: debouncedKeyword || undefined,
        college_id: collegeId,
        research_room_id: roomId,
      }),
    initialPageParam: 1,
    getNextPageParam: (last, all) => {
      const loaded = all.reduce((n, p) => n + (p.list?.length || 0), 0)
      return loaded < (last.total ?? 0) ? all.length + 1 : undefined
    },
    enabled: visible,
  })

  const list = (data?.pages || []).flatMap((p) => p.list || [])

  return (
    <Popup visible={visible} onMaskClick={onClose} bodyStyle={{ height: '70vh', overflowY: 'auto', borderTopLeftRadius: 8, borderTopRightRadius: 8 }}>
      <div style={{ padding: 12 }}>
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 8 }}>
          <strong>选择教师</strong>
          <Button size="small" fill="none" onClick={onClose}>
            取消
          </Button>
        </div>
        <div style={{ display: 'flex', gap: 8, marginBottom: 8 }}>
          <select
            value={collegeId ?? ''}
            onChange={(e) => {
              setCollegeId(e.target.value ? Number(e.target.value) : undefined)
              setRoomId(undefined)
            }}
            style={selectStyle}
          >
            <option value="">全部学院</option>
            {colleges.map((c) => (
              <option key={c.id} value={c.id}>
                {c.name}
              </option>
            ))}
          </select>
          <select
            value={roomId ?? ''}
            onChange={(e) => setRoomId(e.target.value ? Number(e.target.value) : undefined)}
            style={selectStyle}
          >
            <option value="">全部教研室</option>
            {rooms.map((r) => (
              <option key={r.id} value={r.id}>
                {r.name}
              </option>
            ))}
          </select>
        </div>
        <SearchBar
          placeholder="输入教师姓名或工号搜索"
          value={keyword}
          onChange={setKeyword}
        />
        <List style={{ marginTop: 8 }}>
          {list.map((t) => (
            <List.Item
              key={t.id}
              arrow
              onClick={() => onPick(t)}
              description={
                <span style={{ fontSize: 12, color: '#999' }}>
                  {[t.user_no, t.college_name, t.research_room_name]
                    .filter(Boolean)
                    .join(' · ') || '未关联学院'}
                </span>
              }
            >
              {t.username}
            </List.Item>
          ))}
        </List>
        {list.length === 0 && !isFetching && !isLoading && (
          <ErrorBlock status="empty" title="未找到匹配的教师" description="" />
        )}
        {(hasNextPage || isFetching) && (
          <InfiniteScroll
            hasMore={!!hasNextPage}
            loadMore={async () => {
              await fetchNextPage()
            }}
          />
        )}
      </div>
    </Popup>
  )
}

const selectStyle: React.CSSProperties = {
  flex: 1,
  padding: '6px 8px',
  borderRadius: 6,
  border: '1px solid #ddd',
  background: '#fff',
  fontSize: 13,
}
