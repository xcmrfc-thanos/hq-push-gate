import { beforeEach, describe, expect, it } from "vitest";
import {
  addFavorite,
  FAVORITES_STORAGE_KEY,
  loadFavorites,
  MAX_FAVORITES,
  persistFavorites,
  removeFavorite,
} from "./favorites";

describe("screener favorites storage", () => {
  beforeEach(() => {
    localStorage.clear();
  });

  it("损坏 JSON / 非数组安全降级，合法项保留", () => {
    localStorage.setItem(FAVORITES_STORAGE_KEY, "{bad");
    expect(loadFavorites()).toEqual([]);
    localStorage.setItem(FAVORITES_STORAGE_KEY, JSON.stringify({ a: 1 }));
    expect(loadFavorites()).toEqual([]);
    localStorage.setItem(
      FAVORITES_STORAGE_KEY,
      JSON.stringify([
        { id: "f1", name: "方案", condition: { type: "LIMIT_UP" }, sortBy: "pct_desc", savedAt: 1 },
        { id: "bad" },
      ]),
    );
    expect(loadFavorites()).toHaveLength(1);
    expect(loadFavorites()[0]?.name).toBe("方案");
  });

  it("addFavorite 置顶、同名覆盖并限量，持久化后可回读", () => {
    let list = addFavorite([], { condition: { type: "LIMIT_UP" }, sortBy: "pct_desc" }, 100);
    expect(list[0]?.name).toBe("我的选股方案");
    list = addFavorite(
      list,
      { name: "均线多头", condition: { type: "MA_BULL" }, filters: { exclude_st: true }, sortBy: "pct_desc" },
      200,
    );
    expect(list.map((f) => f.name)).toEqual(["均线多头", "我的选股方案"]);
    list = addFavorite(list, { name: "均线多头", condition: { type: "MA_BULL" }, sortBy: "vol_ratio_desc" }, 300);
    expect(list).toHaveLength(2);
    expect(list[0]?.sortBy).toBe("vol_ratio_desc");

    persistFavorites(list);
    expect(loadFavorites().map((f) => f.name)).toEqual(["均线多头", "我的选股方案"]);

    const removed = removeFavorite(list, list[0]?.id ?? "");
    expect(removed).toHaveLength(1);

    let many = list;
    for (let i = 0; i < MAX_FAVORITES + 5; i += 1) {
      many = addFavorite(many, { name: `方案${i}`, condition: { type: "RSI_BELOW" }, sortBy: "rsi_asc" }, 1000 + i);
    }
    expect(many).toHaveLength(MAX_FAVORITES);
  });
});
