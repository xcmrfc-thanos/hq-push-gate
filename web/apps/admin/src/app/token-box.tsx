import { Button, Input, Space } from "antd";
import { useState } from "react";
import { useInternalToken } from "@/shared/api/token";
import { useNotify } from "@/shared/ui/notify";

export function TokenBox() {
  const notify = useNotify();
  const saved = useInternalToken((s) => s.token);
  const setToken = useInternalToken((s) => s.setToken);
  const [draft, setDraft] = useState(saved);

  const save = () => {
    const v = draft.trim();
    if (!v) return notify.warning("请输入 X-Internal-Token");
    setToken(v);
    notify.success("token 已保存（localStorage）");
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
    </Space.Compact>
  );
}
