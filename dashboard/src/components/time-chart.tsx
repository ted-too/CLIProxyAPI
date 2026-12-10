import { scaleLinear } from "d3-scale";
import { area, curveLinear, curveStepAfter, line } from "d3-shape";
import {
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
  type PointerEvent,
} from "react";

import { formatMoment, formatWeekday } from "@/lib/format";
import type { PoolEvent, Vertex } from "@/lib/pool";

const HOUR = 3_600_000;
const MARGIN = { top: 30, right: 16, bottom: 30, left: 48 };
/** A ring in the surface color keeps a label readable where a line passes behind it. */
const HALO = {
  paintOrder: "stroke",
  stroke: "var(--hub-panel)",
  strokeWidth: 4,
  strokeLinejoin: "round",
} as const;

export type ChartSeries = {
  id: string;
  label: string;
  color: string;
  /** What was read: each value holds until the next. */
  recorded: Vertex[];
  /** Where it is heading: straight lines, with two points at one time for a jump. */
  projected: Vertex[];
};

export type ChartMarker = { t: number; v: number; label: string };

const NO_EVENTS: PoolEvent[] = [];
const NO_MARKERS: ChartMarker[] = [];

type TimeChartProps = {
  /** Names what is plotted, for screen readers. */
  title: string;
  from: number;
  to: number;
  now: number;
  yMax: number;
  formatValue: (value: number) => string;
  /** Follows a hovered value, as in "398% left". */
  unit: string;
  series: ChartSeries[];
  /** Jumps to label on the first series, such as a limit resetting. */
  events?: PoolEvent[];
  markers?: ChartMarker[];
  height?: number;
};

function useWidth() {
  const ref = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(0);
  useEffect(() => {
    const element = ref.current;
    if (!element) return;
    const observer = new ResizeObserver(([entry]) =>
      setWidth(Math.floor(entry?.contentRect.width ?? 0)),
    );
    observer.observe(element);
    return () => observer.disconnect();
  }, []);
  return [ref, width] as const;
}

/** A step series' value at a time: the last reading at or before it. */
function stepValue(vertices: Vertex[], t: number): number | null {
  let value: number | null = null;
  for (const vertex of vertices) {
    if (vertex.t > t) break;
    value = vertex.v;
  }
  return value;
}

/** A line's value at a time; at a jump, the value after it. */
function lineValue(vertices: Vertex[], t: number): number | null {
  let before: Vertex | undefined;
  for (const vertex of vertices) {
    if (vertex.t > t) {
      if (!before) return null;
      if (vertex.t === before.t) return vertex.v;
      return before.v + ((vertex.v - before.v) * (t - before.t)) / (vertex.t - before.t);
    }
    before = vertex;
  }
  return before && before.t === t ? before.v : null;
}

function valueOf(series: ChartSeries, t: number, now: number): number | null {
  return t <= now ? stepValue(series.recorded, t) : lineValue(series.projected, t);
}

function localMidnights(from: number, to: number): number[] {
  const days: number[] = [];
  const cursor = new Date(from);
  cursor.setHours(0, 0, 0, 0);
  while (cursor.getTime() <= to) {
    days.push(cursor.getTime());
    cursor.setDate(cursor.getDate() + 1);
  }
  return days;
}

/** Recorded and projected lines over time, with a crosshair that reads every series at once. */
export function TimeChart({
  title,
  from,
  to,
  now,
  yMax,
  formatValue,
  unit,
  series,
  events = NO_EVENTS,
  markers = NO_MARKERS,
  height = 320,
}: TimeChartProps) {
  const [ref, width] = useWidth();
  const [hover, setHover] = useState<number | null>(null);
  const clipId = useId();
  const innerWidth = Math.max(0, width - MARGIN.left - MARGIN.right);
  const innerHeight = height - MARGIN.top - MARGIN.bottom;
  const x = useMemo(
    () => scaleLinear().domain([from, to]).range([0, innerWidth]),
    [from, to, innerWidth],
  );
  const y = useMemo(
    () => scaleLinear().domain([0, yMax]).range([innerHeight, 0]),
    [yMax, innerHeight],
  );

  const days = useMemo(() => localMidnights(from, to), [from, to]);
  const dayWidth = days.length > 1 ? x(days[1] as number) - x(days[0] as number) : innerWidth;
  const labelEvery = dayWidth >= 52 ? 1 : dayWidth >= 26 ? 2 : 4;
  const nowVisible = now >= from && now <= to;
  const recordedEnd = Math.min(now, to);

  const paths = useMemo(() => {
    const stepLine = line<Vertex>()
      .x((d) => x(d.t))
      .y((d) => y(d.v))
      .curve(curveStepAfter);
    const stepArea = area<Vertex>()
      .x((d) => x(d.t))
      .y0(y(0))
      .y1((d) => y(d.v))
      .curve(curveStepAfter);
    const straightLine = line<Vertex>()
      .x((d) => x(d.t))
      .y((d) => y(d.v))
      .curve(curveLinear);
    const straightArea = area<Vertex>()
      .x((d) => x(d.t))
      .y0(y(0))
      .y1((d) => y(d.v))
      .curve(curveLinear);
    return series.map((item) => {
      const recorded = item.recorded.filter((vertex) => vertex.t <= recordedEnd);
      const last = recorded.at(-1);
      // The last reading holds until now.
      if (last && last.t < recordedEnd) recorded.push({ t: recordedEnd, v: last.v });
      const projected = item.projected.filter((vertex) => vertex.t <= to);
      return {
        id: item.id,
        color: item.color,
        recordedLine: stepLine(recorded) ?? "",
        recordedArea: stepArea(recorded) ?? "",
        projectedLine: straightLine(projected) ?? "",
        projectedArea: straightArea(projected) ?? "",
      };
    });
  }, [series, x, y, recordedEnd, to]);

  const lead = series[0];
  const showArea = series.length === 1;

  const eventLabels = useMemo(() => {
    if (!lead) return [];
    const placed: { x: number; y: number; text: string }[] = [];
    for (const event of events.toSorted((a, b) => a.t - b.t)) {
      if (event.t < from || event.t > to || event.gain < 0.5) continue;
      const value = valueOf(lead, event.t, now);
      if (value === null) continue;
      const lx = x(event.t);
      let ly = y(Math.min(value, yMax)) - 8;
      // Labels that would touch are lifted clear of each other rather than dropped.
      while (placed.some((other) => Math.abs(other.x - lx) < 44 && Math.abs(other.y - ly) < 13))
        ly -= 13;
      placed.push({
        x: lx,
        y: Math.max(ly, -MARGIN.top + 22),
        text: `+${Math.round(event.gain)}%`,
      });
    }
    return placed;
  }, [events, lead, from, to, now, x, y, yMax]);

  const readout = useMemo(() => {
    if (hover === null) return null;
    const rows = series.map((item) => ({
      id: item.id,
      label: item.label,
      color: item.color,
      value: valueOf(item, hover, now),
    }));
    return { t: hover, rows, projected: hover > now };
  }, [hover, series, now]);

  const moveTo = (event: PointerEvent<SVGRectElement>) => {
    const bounds = event.currentTarget.getBoundingClientRect();
    const t = x.invert(event.clientX - bounds.left);
    setHover(Math.max(from, Math.min(to, t)));
  };

  const stepWith = (event: KeyboardEvent<SVGRectElement>) => {
    const delta = event.key === "ArrowLeft" ? -HOUR : event.key === "ArrowRight" ? HOUR : 0;
    if (delta === 0) {
      if (event.key === "Escape") setHover(null);
      return;
    }
    event.preventDefault();
    setHover((current) =>
      Math.max(from, Math.min(to, (current ?? now) + delta * (event.shiftKey ? 6 : 1))),
    );
  };

  const yTicks = [0, yMax / 2, yMax];
  const hoverX = readout ? x(readout.t) : 0;

  return (
    <div ref={ref} className="relative w-full" style={{ height }}>
      {width > 0 && (
        <svg
          width={width}
          height={height}
          role="img"
          aria-label={title}
          className="block overflow-visible"
        >
          <defs>
            <clipPath id={clipId}>
              <rect
                x={0}
                y={-MARGIN.top}
                width={innerWidth}
                height={innerHeight + MARGIN.top + 1}
              />
            </clipPath>
          </defs>
          <g transform={`translate(${MARGIN.left},${MARGIN.top})`}>
            {days.map((day) => (
              <line
                key={day}
                x1={x(day)}
                x2={x(day)}
                y1={0}
                y2={innerHeight}
                stroke="var(--hub-grid)"
                strokeWidth={1}
              />
            ))}
            {yTicks.map((tick) => (
              <g key={tick}>
                <line
                  x1={0}
                  x2={innerWidth}
                  y1={y(tick)}
                  y2={y(tick)}
                  stroke="var(--hub-grid)"
                  strokeWidth={1}
                />
                <text
                  x={-10}
                  y={y(tick)}
                  dy="0.32em"
                  textAnchor="end"
                  className="fill-ink-subtle text-[11px] tabular-nums"
                >
                  {formatValue(tick)}
                </text>
              </g>
            ))}
            {days.map((day, index) => {
              const center = x(day + 12 * HOUR);
              if (index % labelEvery !== 0 || center < 12 || center > innerWidth - 12) return null;
              return (
                <text
                  key={day}
                  x={center}
                  y={innerHeight + 20}
                  textAnchor="middle"
                  className="fill-ink-subtle text-[11px]"
                >
                  {formatWeekday(day)}
                </text>
              );
            })}

            <g clipPath={`url(#${clipId})`}>
              {paths.map((path) => (
                <g key={path.id} style={{ color: path.color }}>
                  {showArea && <path d={path.recordedArea} fill="currentColor" opacity={0.12} />}
                  {showArea && <path d={path.projectedArea} fill="currentColor" opacity={0.05} />}
                  <path
                    d={path.recordedLine}
                    fill="none"
                    stroke="currentColor"
                    strokeWidth={2}
                    strokeLinejoin="round"
                    strokeLinecap="round"
                  />
                  <path
                    d={path.projectedLine}
                    fill="none"
                    stroke="currentColor"
                    strokeWidth={2}
                    strokeDasharray="5 5"
                    strokeLinejoin="round"
                    strokeLinecap="round"
                  />
                </g>
              ))}
            </g>

            {eventLabels.map((label) => (
              <text
                key={`${label.x}:${label.y}`}
                x={label.x}
                y={label.y}
                textAnchor="middle"
                style={HALO}
                className="fill-ink-muted text-[11px] tabular-nums"
              >
                {label.text}
              </text>
            ))}

            {nowVisible && (
              <g>
                <line
                  x1={x(now)}
                  x2={x(now)}
                  y1={-8}
                  y2={innerHeight + 6}
                  stroke="var(--hub-border-strong)"
                  strokeWidth={1}
                />
                <text x={x(now)} y={-14} textAnchor="middle" className="fill-ink-muted text-[11px]">
                  Now
                </text>
                {series.map((item) => {
                  const value = stepValue(item.recorded, now);
                  if (value === null) return null;
                  return (
                    <circle
                      key={item.id}
                      cx={x(now)}
                      cy={y(value)}
                      r={4}
                      fill={item.color}
                      stroke="var(--hub-panel)"
                      strokeWidth={2}
                    />
                  );
                })}
              </g>
            )}

            {markers.map((marker) => {
              if (marker.t < from || marker.t > to) return null;
              const mx = x(marker.t);
              const anchor = mx > innerWidth - 90 ? "end" : mx < 90 ? "start" : "middle";
              return (
                <g key={marker.label}>
                  <circle
                    cx={mx}
                    cy={y(marker.v)}
                    r={4.5}
                    fill="var(--hub-panel)"
                    stroke="var(--hub-fg)"
                    strokeWidth={2}
                  />
                  <text
                    x={mx}
                    y={y(marker.v) - 14}
                    textAnchor={anchor}
                    style={HALO}
                    className="fill-ink text-[12px] font-medium"
                  >
                    {marker.label}
                  </text>
                </g>
              );
            })}

            {readout && (
              <g pointerEvents="none">
                <line
                  x1={hoverX}
                  x2={hoverX}
                  y1={0}
                  y2={innerHeight}
                  stroke="var(--hub-text-subtle)"
                  strokeWidth={1}
                />
                {readout.rows.map((row) =>
                  row.value === null ? null : (
                    <circle
                      key={row.id}
                      cx={hoverX}
                      cy={y(Math.min(row.value, yMax))}
                      r={4}
                      fill={row.color}
                      stroke="var(--hub-panel)"
                      strokeWidth={2}
                    />
                  ),
                )}
              </g>
            )}

            <rect
              x={0}
              y={0}
              width={innerWidth}
              height={innerHeight}
              fill="transparent"
              tabIndex={0}
              aria-label={`${title}. Use the left and right arrow keys to read values.`}
              className="cursor-crosshair outline-none focus-visible:stroke-line-strong"
              onPointerMove={moveTo}
              onPointerDown={moveTo}
              onPointerLeave={() => setHover(null)}
              onKeyDown={stepWith}
              onBlur={() => setHover(null)}
            />
          </g>
        </svg>
      )}

      {readout && (
        <div
          role="status"
          className="pointer-events-none absolute top-0 z-10 max-w-64 rounded-lg border border-line-strong bg-control px-2.5 py-1.5 text-[13px] leading-5 text-ink shadow-lg"
          style={
            hoverX > innerWidth / 2
              ? { right: width - MARGIN.left - hoverX + 10, top: MARGIN.top }
              : { left: MARGIN.left + hoverX + 10, top: MARGIN.top }
          }
        >
          <div className="whitespace-nowrap text-ink-muted">
            {formatMoment(readout.t)}
            {readout.projected && " · projected"}
          </div>
          {readout.rows.map((row) => (
            <div key={row.id} className="flex items-center gap-2 whitespace-nowrap">
              {series.length > 1 && (
                <span
                  aria-hidden
                  className="h-0.5 w-3 rounded-full"
                  style={{ background: row.color }}
                />
              )}
              <span className="font-medium tabular-nums">
                {row.value === null ? "No reading" : `${formatValue(row.value)} ${unit}`}
              </span>
              {series.length > 1 && <span className="truncate text-ink-muted">{row.label}</span>}
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

/** The key under a chart: which stroke is which. */
export function ChartLegend({
  series,
  showProjection = true,
}: {
  series: Pick<ChartSeries, "id" | "label" | "color">[];
  showProjection?: boolean;
}) {
  return (
    <div className="flex flex-wrap items-center gap-x-5 gap-y-1.5 text-[13px] text-ink-muted">
      {series.length > 1 &&
        series.map((item) => (
          <span key={item.id} className="inline-flex items-center gap-2">
            <span
              aria-hidden
              className="h-0.5 w-4 rounded-full"
              style={{ background: item.color }}
            />
            {item.label}
          </span>
        ))}
      <span className="inline-flex items-center gap-2">
        <svg
          aria-hidden
          width="18"
          height="4"
          className="text-ink-muted"
          style={series.length === 1 ? { color: series[0]?.color } : undefined}
        >
          <line
            x1="1"
            x2="17"
            y1="2"
            y2="2"
            stroke="currentColor"
            strokeWidth="2"
            strokeLinecap="round"
          />
        </svg>
        Recorded
      </span>
      {showProjection && (
        <span className="inline-flex items-center gap-2">
          <svg
            aria-hidden
            width="18"
            height="4"
            className="text-ink-muted"
            style={series.length === 1 ? { color: series[0]?.color } : undefined}
          >
            <line
              x1="1"
              x2="17"
              y1="2"
              y2="2"
              stroke="currentColor"
              strokeWidth="2"
              strokeLinecap="round"
              strokeDasharray="4 4"
            />
          </svg>
          Projected
        </span>
      )}
    </div>
  );
}
