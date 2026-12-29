-- 133: widget_sites 支持按站点指定文字 agent 与语音 agent。
-- 为空表示跟随 owner 的账号级默认托管 agent，存量站点行为不变。

ALTER TABLE widget_sites
  ADD COLUMN IF NOT EXISTS text_agent_id BIGINT;

ALTER TABLE widget_sites
  ADD COLUMN IF NOT EXISTS voice_agent_id BIGINT;
