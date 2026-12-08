-- 024 课表明细增加「课程性质」（教务数据：专业实践课 / 创新实践类选修课 等）
-- 用于评教任务按课程性质自动匹配评价模板（实践类 → 实践教学模板）。
-- 幂等：列已存在时由迁移器忽略 1060 Duplicate column。
ALTER TABLE `course_schedule_detail`
  ADD COLUMN `course_nature` VARCHAR(64) NULL COMMENT '课程性质（教务：专业实践课/创新实践类选修课等）' AFTER `class_info`;
