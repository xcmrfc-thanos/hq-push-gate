import type { AITypeMeta, CondNode, GroupKey } from "@hq/shared";

/** 移动端条件行草稿：输入框是字符串，编译时按字段类型转换。 */
export interface LeafDraft {
  meta: AITypeMeta;
  values: Record<string, string | boolean | undefined>;
}

/** 草稿 → schema v2 条件：单行为叶子，多行按且/或组合（移动端不做嵌套组）。空草稿返回 null。 */
export function compileDrafts(items: LeafDraft[], joiner: GroupKey): CondNode | null {
  if (items.length === 0) return null;
  const leaves = items.map(({ meta, values }) => {
    const cond: CondNode = { type: meta.type };
    for (const f of meta.fields) {
      const v = values[f.name];
      if (v === undefined || v === "" || v === false) continue;
      if (f.type === "float") cond[f.name] = Number(v);
      else if (f.type === "bool") cond[f.name] = v === true;
      else cond[f.name] = String(v);
    }
    return cond;
  });
  return leaves.length === 1 ? (leaves[0] as CondNode) : { [joiner]: leaves };
}
