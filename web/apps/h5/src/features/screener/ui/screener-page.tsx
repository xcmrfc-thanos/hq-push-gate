import { Button, ErrorBlock } from "antd-mobile";
import { useH5Screener } from "../model/use-h5-screener";
import { SaveRadarPopup } from "./save-radar-popup";
import { ScreenerBuilder } from "./screener-builder";
import { ScreenerFilters } from "./screener-filters";
import { ScreenerResults } from "./screener-results";
import { ScreenerToolbar } from "./screener-toolbar";

/** H5 AI 选股工作台：薄编排容器，状态与请求集中在 useH5Screener 无头 Hook 中。 */
export function ScreenerPage() {
  const s = useH5Screener();

  if (s.meta.isError) {
    return (
      <ErrorBlock status="default" title="条件元数据加载失败" description="">
        <Button color="primary" size="small" onClick={() => void s.meta.refetch()}>
          重试
        </Button>
      </ErrorBlock>
    );
  }

  return (
    <div style={{ padding: 12 }}>
      <ScreenerToolbar
        hasCondition={s.cond !== null}
        nl={s.nl}
        onNlChange={s.setNl}
        chatPending={s.chatPending}
        canUndo={s.canUndo}
        turns={s.turns}
        explain={s.explain}
        onDismissExplain={() => s.setExplain(null)}
        onSendChat={s.sendChat}
        onApplyTemplate={s.applyTemplate}
        onUndo={s.undoLastTurn}
        onReset={s.resetChat}
      />

      <ScreenerFilters
        market={s.market}
        onMarketChange={s.changeMarket}
        sortBy={s.sortBy}
        sortOptions={s.sortOptions}
        onSortChange={s.changeSortBy}
        filters={s.filters}
        activeFilters={s.activeFilters}
        boardOptions={s.boardOptions}
        onFiltersChange={s.applyFilters}
        onRemoveFilter={s.removeFilterKey}
      />

      <ScreenerBuilder
        ready={Boolean(s.meta.data)}
        types={s.types}
        maxItems={s.meta.data?.groups?.max_items ?? 10}
        items={s.items}
        joiner={s.joiner}
        onJoinerChange={s.setJoiner}
        pickerIdx={s.pickerIdx}
        onPickerOpen={s.setPickerIdx}
        onPickerClose={() => s.setPickerIdx(null)}
        onPatchDraft={s.patchDraft}
        onSetDraftValue={s.setDraftValue}
        onSetDrafts={s.setDrafts}
        loading={s.screenPending}
        onRun={s.runCompiled}
      />

      {s.result && (
        <ScreenerResults
          result={s.result}
          resultHasDaily={s.resultHasDaily}
          subscribingSymbol={s.subscribingSymbol}
          onSubscribe={s.subscribe}
          onOpenSaveRadar={s.openSaveRadar}
        />
      )}

      <SaveRadarPopup
        visible={s.radarOpen}
        name={s.radarName}
        onNameChange={s.setRadarName}
        interval={s.radarInterval}
        onIntervalChange={s.setRadarInterval}
        channel={s.radarChannel}
        onChannelChange={s.setRadarChannel}
        tradingHoursOnly={s.radarTradingHours}
        onTradingHoursChange={s.setRadarTradingHours}
        previewFetching={s.previewQuery.isFetching}
        previewError={s.previewQuery.isError}
        previewData={s.previewQuery.data}
        saving={s.saveRadarPending}
        onClose={() => s.setRadarOpen(false)}
        onSave={s.saveRadar}
      />
    </div>
  );
}
