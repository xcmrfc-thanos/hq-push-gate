import { beforeEach, describe, expect, it } from "vitest";
import { createWatchlistStore, DEFAULT_WATCHLIST_GROUP_ID, WATCHLIST_STORAGE_KEY, watchlistStore } from "./watchlist";

describe("watchlistStore 共享自选分组", () => {
  beforeEach(() => {
    localStorage.clear();
  });

  it("初始含默认分组；addSymbols 去重保序并忽略不存在分组", () => {
    const store = createWatchlistStore("test-watchlist-basic");
    expect(store.getState().groups).toHaveLength(1);
    expect(store.getState().activeGroupId).toBe(DEFAULT_WATCHLIST_GROUP_ID);

    store
      .getState()
      .addSymbols(DEFAULT_WATCHLIST_GROUP_ID, [" A_SHARE:600000 ", "A_SHARE:600001", "A_SHARE:600000", ""]);
    store.getState().addSymbols(DEFAULT_WATCHLIST_GROUP_ID, ["A_SHARE:600001", "HK:00700"]);
    store.getState().addSymbols("not-exist", ["US:AAPL"]);
    expect(store.getState().groups[0]?.symbols).toEqual(["A_SHARE:600000", "A_SHARE:600001", "HK:00700"]);
  });

  it("createGroup 返回新 id 并切换 active；deleteGroup 回落剩余分组", () => {
    const store = createWatchlistStore("test-watchlist-groups");
    const id = store.getState().createGroup(" 科技 ", ["A_SHARE:600000"]);
    expect(id).toBeTruthy();
    expect(store.getState().activeGroupId).toBe(id);
    expect(store.getState().groups.map((g) => g.name)).toEqual(["默认分组", "科技"]);
    expect(store.getState().groups[1]?.symbols).toEqual(["A_SHARE:600000"]);

    store.getState().setActiveGroup(DEFAULT_WATCHLIST_GROUP_ID);
    expect(store.getState().activeGroupId).toBe(DEFAULT_WATCHLIST_GROUP_ID);
    store.getState().deleteGroup(id);
    expect(store.getState().groups).toHaveLength(1);

    const id2 = store.getState().createGroup("金融");
    store.getState().deleteGroup(DEFAULT_WATCHLIST_GROUP_ID);
    expect(store.getState().activeGroupId).toBe(id2);
  });

  it("removeSymbols 支持指定分组与单条活动分组移除", () => {
    const store = createWatchlistStore("test-watchlist-remove");
    store.getState().addSymbols(DEFAULT_WATCHLIST_GROUP_ID, ["A_SHARE:600000", "A_SHARE:600001"]);
    store.getState().removeSymbols(DEFAULT_WATCHLIST_GROUP_ID, ["A_SHARE:600000"]);
    expect(store.getState().groups[0]?.symbols).toEqual(["A_SHARE:600001"]);
    store.getState().removeSymbols("A_SHARE:600001");
    expect(store.getState().groups[0]?.symbols).toEqual([]);
  });

  it("持久化至 localStorage 且导出全局单例", () => {
    const key = "test-watchlist-persist";
    const store = createWatchlistStore(key);
    store.getState().addSymbols(DEFAULT_WATCHLIST_GROUP_ID, ["A_SHARE:600519"]);
    const raw = localStorage.getItem(key);
    expect(raw).toBeTruthy();
    expect(JSON.parse(raw ?? "{}").state.groups[0].symbols).toEqual(["A_SHARE:600519"]);

    expect(WATCHLIST_STORAGE_KEY).toBe("hq-watchlist");
    expect(typeof watchlistStore.getState().addSymbols).toBe("function");
    expect(watchlistStore.getState().groups.length).toBeGreaterThanOrEqual(1);
  });
});
