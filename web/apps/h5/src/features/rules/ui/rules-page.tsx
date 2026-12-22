import { type AlertRule, type DryRunRuleResp, fmtPct, fmtPrice, fmtVol } from "@hq/shared";
import { queryKeys, rulesQuery, useInvalidatingMutation } from "@hq/web-core";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Button, Dialog, Empty, ErrorBlock, List, Switch } from "antd-mobile";
import { useState } from "react";
import { api } from "@/shared/api";
import { toast } from "@/shared/ui/toast";
import { describeRule, ruleTypeLabel } from "../lib/describe-rule";

function DryRunOutcome({ rule, result }: { rule: AlertRule; result: DryRunRuleResp }) {
  return (
    <div data-testid="dry-run-result" style={{ fontSize: 13, lineHeight: 1.8 }}>
      <div>
        规则：{rule.symbol} · {ruleTypeLabel(rule.ruleType)}
      </div>
      <div>条件：{describeRule(rule)}</div>
      <div>
        匹配结果：
        <strong style={{ color: result.matched ? "#cf1322" : "#3f8600" }}>{result.matched ? "命中" : "未命中"}</strong>
      </div>
      <div>
        当前价：<span className="num">{fmtPrice(result.currentPrice)}</span>
      </div>
      <div>
        当前涨跌幅：<span className="num">{fmtPct(result.currentPct)}</span>
      </div>
      <div>
        成交量：<span className="num">{fmtVol(result.currentVolume)}</span>
      </div>
      <div>
        成交额：<span className="num">{fmtVol(result.currentAmount)}</span>
      </div>
      <div>原因：{result.reason || "—"}</div>
    </div>
  );
}

/** H5 规则管理：查看已建规则、试跑快照对比、启停开关、删除（与 PC 规则页共用 /api/v1/rules 契约）。 */
export function RulesPage() {
  const rules = useQuery(rulesQuery(api));
  const [dryRunResult, setDryRunResult] = useState<{ rule: AlertRule; result: DryRunRuleResp } | null>(null);
  const updateStatus = useInvalidatingMutation(
    ({ id, enabled }: { id: string; enabled: boolean }) => api.updateRuleStatus(id, enabled ? 1 : 0),
    [queryKeys.rules()],
  );
  const remove = useInvalidatingMutation((id: string) => api.deleteRule(id), [queryKeys.rules()]);
  const dryRun = useMutation({
    mutationFn: (rule: AlertRule) =>
      api.dryRunRule({
        market: rule.market,
        symbol: rule.symbol,
        ruleType: rule.ruleType,
        condition: rule.condition,
      }),
  });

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

  const onDryRun = (rule: AlertRule) => {
    if (!rule.id) return;
    dryRun.mutate(rule, {
      onSuccess: (result) => setDryRunResult({ rule, result }),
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
                  <Button
                    size="mini"
                    color="primary"
                    fill="outline"
                    loading={dryRun.isPending && dryRun.variables?.id === id}
                    onClick={() => onDryRun(rule)}
                  >
                    试跑
                  </Button>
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
      <Dialog
        visible={dryRunResult !== null}
        title="规则试跑结果"
        content={dryRunResult ? <DryRunOutcome rule={dryRunResult.rule} result={dryRunResult.result} /> : null}
        closeOnAction
        onClose={() => setDryRunResult(null)}
        actions={[[{ key: "ok", text: "关闭", bold: true }]]}
      />
    </div>
  );
}
