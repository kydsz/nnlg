import { useMemo } from 'react'
import { useQuery } from '@tanstack/react-query'
import { scheduleApi } from '@/api/modules/schedule'
import type { SemesterConfig } from '@/api/types'

/**
 * 移动端页面共用的学期数据：学期配置、学期下拉选项（倒序）、当前学期。
 * queryKey 与首页一致，多页共享缓存。
 */
export function useSemesters() {
  const { data: semesterConfigs } = useQuery({
    queryKey: ['semester-configs'],
    queryFn: () => scheduleApi.semesterConfigs(),
  })
  const { data: currentSemester } = useQuery({
    queryKey: ['semester-current'],
    queryFn: () => scheduleApi.currentSemester(),
  })
  const configList: SemesterConfig[] = semesterConfigs || []
  // 当前学期置顶：避免加载瞬间/接口异常时下拉默认显示排在最前的未来学期
  const semesterOptions = useMemo(() => {
    const all = Array.from(new Set(configList.map((c) => c.semester))).sort().reverse()
    const current =
      currentSemester?.semester || configList.find((c) => c.is_current)?.semester
    if (current && all.includes(current)) {
      return [current, ...all.filter((s) => s !== current)]
    }
    return all
  }, [configList, currentSemester])
  return { configList, semesterOptions, currentSemester }
}
