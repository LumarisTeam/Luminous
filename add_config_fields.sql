-- 注意事项：
-- 1. 执行前请务必确认并替换为真实的配置表名。
-- 2. 当前表名使用占位符 [YOUR_CONFIG_TABLE_NAME]，
--    执行前必须替换，不能直接执行。
-- 3. 如果配置表数据量较大，执行 ALTER TABLE 前需评估是否会导致锁表，
--    建议在低峰期执行或使用在线 DDL 工具。
-- 4. 执行前请检查目标字段是否已经存在，避免重复添加导致 SQL 执行失败。
--
-- 表名占位符说明：
--   `[YOUR_CONFIG_TABLE_NAME]` 整体为占位符（含方括号），
--   请将其整体替换为真实配置表名，例如 `sys_config`。

ALTER TABLE `[YOUR_CONFIG_TABLE_NAME]`
    ADD COLUMN `graduate_login`            TINYINT(1) NOT NULL DEFAULT 0 COMMENT '研究生系统登录，默认值需由前端或配置后台进行灰度控制',
    ADD COLUMN `calendar_subscription`     TINYINT(1) NOT NULL DEFAULT 0 COMMENT '课表日历订阅，默认值需由前端或配置后台进行灰度控制',
    ADD COLUMN `school_navigation`         TINYINT(1) NOT NULL DEFAULT 0 COMMENT '校园网址导航，默认值需由前端或配置后台进行灰度控制',
    ADD COLUMN `payment_qrcode`            TINYINT(1) NOT NULL DEFAULT 0 COMMENT '校园卡付款码，默认值需由前端或配置后台进行灰度控制',
    ADD COLUMN `payment_transactions`      TINYINT(1) NOT NULL DEFAULT 0 COMMENT '校园卡消费流水，默认值需由前端或配置后台进行灰度控制',
    ADD COLUMN `electricity_usage_history` TINYINT(1) NOT NULL DEFAULT 0 COMMENT '用电历史与统计图表，默认值需由前端或配置后台进行灰度控制',
    ADD COLUMN `electricity_recharge`      TINYINT(1) NOT NULL DEFAULT 0 COMMENT '电费充值入口，默认值需由前端或配置后台进行灰度控制',
    ADD COLUMN `electricity_subscription`  TINYINT(1) NOT NULL DEFAULT 0 COMMENT '电费余额邮件提醒，默认值需由前端或配置后台进行灰度控制';
