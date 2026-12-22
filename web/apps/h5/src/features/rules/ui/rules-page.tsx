import type { AlertRule } from "@hq/shared";
import { queryKeys, rulesQuery, useInvalidatingMutation } from "@hq/web-core";
import { useQuery } from "@tanstack/react-query";
import { Button, Dialog, Empty, ErrorBlock, List, Switch } from "antd-mobile";
import { api } from "@/shared/api";
import { toast } from "@/shared/ui/toast";
import { describeRule, ruleTypeLabel } from "../lib/describe-rule";

/** H5 规则管理：查看已建规则、启停开关、删除（与 PC 规则页共用 /api/v1/rules 契约）。 */
export function RulesPage() {
  const rules = useQuery(rulesQuery(api));
  const updateStatus = useInvalidatingMutation(
    ({ id, enabled }: { id: string; enabled: boolean }) => api.updateRuleStatus(id, enabled ? 1 : 0),
    [queryKeys.rules()],
  );
  const remove = useInvalidatingMutation((id: string) => api.deleteRule(id), [queryKeys.rules()]);

  const onDelete = async (rule: AlertRule) => {
    if (!rule.id) return;
    const confirmed = await Dialog.confirm({
      content: `确定删除 ${rule.symbol} 的这条预警规则？`,
      confirmText: "删除",
      cancelText: "取消",
    });
    if (!confirmed) return;
    remove.mutate(rule.id, {
      onSuccess: () => toast.success("规则已删除"),
      onError: (e) => toast.error(e),
    });
  };

  if (rules.isError) {
    return (
      <ErrorBlock status="default" title="规则加载失败" description="">
        <Button color="primary" size="small" onClick={() => void rules.refetch()}>
          重试
        </Button>
      </ErrorBlock>
    );
  }

  const list = rules.data ?? [];

  return (
    <div className="fade-in" style={{ paddingBottom: 12 }}>
      <List header={`预警规则${rules.isPending ? "" : ` · ${list.length} 条`}`}>
        {rules.isPending && <List.Item>加载中…</List.Item>}
        {!rules.isPending && list.length === 0 && (
          <Empty style={{ padding: 48 }} description="暂无规则，可在选股页订阅创建" />
        )}
        {list.map((rule, index) => {
          const id = rule.id;
          return (
            <List.Item
              key={id ?? `${rule.market}:${rule.symbol}:${rule.ruleType}:${index}`}
              title={
                <span>
                  {rule.symbol} · {ruleTypeLabel(rule.ruleType)}
                </span>
              }
              description={
                <>
                  {describeRule(rule)}
                  <br />
                  冷却 {rule.cooldownSec}s{typeof rule.version === "number" ? ` · v${rule.version}` : ""}
                </>
              }
              extra={
                <div style={{ display: "flex", alignItems: "center", gap: 6 }}>
                  <Switch
                    checked={rule.status === 1}
                    loading={updateStatus.isPending && updateStatus.variables?.id === id}
                    onChange={(enabled) => {
                      if (id != null) {
                        updateStatus.mutate({ id, enabled }, { onError: (e) => toast.error(e) });
                      }
                    }}
                  />
                  <Button
                    size="mini"
                    color="danger"
                    fill="none"
                    loading={remove.isPending && remove.variables === id}
                    onClick={() => void onDelete(rule)}
                  >
                    删除
                  </Button>
                </div>
              }
            />
          );
        })}
      </List>
    </div>
  );
}
