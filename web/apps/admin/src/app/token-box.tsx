import { Button, Input, Space } from "antd";
import { useState } from "react";
import { queryClient } from "@/shared/api/client";
import { useInternalToken } from "@/shared/api/token";
import { useNotify } from "@/shared/ui/notify";

export function TokenBox() {
  const notify = useNotify();
  const saved = useInternalToken((s) => s.token);
  const setToken = useInternalToken((s) => s.setToken);
  const clearToken = useInternalToken((s) => s.clearToken);
  const [draft, setDraft] = useState(saved);

  const save = () => {
    const v = draft.trim();
    if (!v) return notify.warning("请输入 X-Internal-Token");
    setToken(v);
    void queryClient.invalidateQueries();
    notify.success("token 已保存（localStorage，已刷新查询缓存）");
  };

  const clear = () => {
    clearToken();
    setDraft("");
    notify.success("已清空令牌并退出（查询缓存已重置）");
  };

  return (
    <Space.Compact style={{ marginLeft: "auto" }}>
      <Input.Password
        placeholder="X-Internal-Token"
        aria-label="X-Internal-Token"
        style={{ width: 240 }}
        value={draft}
        onChange={(e) => setDraft(e.target.value)}
        onPressEnter={save}
      />
      <Button type="primary" onClick={save}>
        保存
      </Button>
      <Button danger onClick={clear} title="清除 localStorage 中的 hq-admin-token 并重置查询缓存">
        清空令牌
      </Button>
    </Space.Compact>
  );
}
