import { useEffect, useState, type HTMLAttributes } from "react";
import { Card, Segmented, Table, Typography } from "antd";
import type { ColumnsType } from "antd/es/table";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import PageHeader from "../../../components/PageHeader";
import { Button } from "../../../components/ui/button";
import { ConsoleIcon } from "../../../ui-kit/consoleIcons";
import { ComplexDiagram, SimpleDiagram } from "./TopologyDiagrams";

type Layout = "simple" | "complex";
type Lane = "edge" | "mgmt" | "serve" | "store" | "compute" | "host";
type Kind = "listen" | "auto" | "network" | "optional";

/** A setting the diagram numbers: what kind it is and the traffic it colours. */
interface Setting {
  n: number;
  kind: Kind;
  lane: Lane;
}

const SETTINGS: Record<Layout, Setting[]> = {
  simple: [
    { n: 1, kind: "listen", lane: "edge" },
    { n: 2, kind: "auto", lane: "mgmt" },
    { n: 3, kind: "network", lane: "compute" },
  ],
  complex: [
    { n: 1, kind: "listen", lane: "edge" },
    { n: 2, kind: "listen", lane: "edge" },
    { n: 3, kind: "listen", lane: "mgmt" },
    { n: 4, kind: "auto", lane: "mgmt" },
    { n: 5, kind: "network", lane: "serve" },
    { n: 6, kind: "network", lane: "store" },
    { n: 7, kind: "network", lane: "compute" },
    { n: 8, kind: "optional", lane: "host" },
  ],
};

const LEGEND: { key: string; lane: Lane; dashed?: boolean }[] = [
  { key: "external", lane: "edge" },
  { key: "management", lane: "mgmt" },
  { key: "serving", lane: "serve" },
  { key: "storageSync", lane: "store" },
  { key: "compute", lane: "compute" },
  { key: "hostAccess", lane: "host", dashed: true },
];

const refOf = (layout: Layout, n: number) => `${layout === "simple" ? "s" : "f"}${n}`;

const DEMO_STEP_MS = 3200;

/** Demo steps group table rows: the simple topology is one row per step, the
 * complex topology merges its eight settings into six traffic stories. */
const DEMO_GROUPS: Record<Layout, number[][]> = {
  simple: [[1], [2], [3]],
  complex: [[1, 2], [3, 4], [5], [6], [7], [8]],
};

const circleNum = (n: number) => String.fromCharCode(0x2460 + n - 1);

/**
 * Two typical deployments drawn with the traffic each network carries, and a
 * table of every setting involved: where it is set, what it does and what it
 * does not decide. Pointing at a number on the diagram or a table row
 * highlights the other. The optional demo walks either topology one traffic
 * story at a time; it never changes the diagram or the hover interaction.
 */
function TopologyExamples() {
  const { t } = useTranslation("networks");
  const [layout, setLayout] = useState<Layout>("simple");
  const [lit, light] = useState<string | null>(null);
  const [demo, setDemo] = useState(false);
  const [step, setStep] = useState(0);
  const [playing, setPlaying] = useState(true);
  const row = (n: number, field: string) => t(`topology.${layout}.rows.${n}.${field}`);

  const groups = DEMO_GROUPS[layout];
  const group = groups[step] ?? groups[0];

  useEffect(() => {
    if (!demo || !playing) return;
    const timer = window.setInterval(
      () => setStep((current) => (current + 1) % groups.length),
      DEMO_STEP_MS,
    );
    return () => window.clearInterval(timer);
  }, [demo, playing, layout, groups.length]);

  // Demo mode owns the highlight while it runs; hover takes over again on exit.
  // A complex step can light two rows at once (①② / ③④).
  const demoRefs: string[] = demo ? group.map((n) => refOf(layout, n)) : [];
  const litRefs = demoRefs.length > 0 ? demoRefs : lit ? [lit] : [];
  const flowRefs = demoRefs;
  const stopDemo = () => { setDemo(false); setPlaying(true); setStep(0); light(null); };
  const changeStep = (delta: number) => {
    setPlaying(false);
    setStep((current) => (current + delta + groups.length) % groups.length);
  };

  // The note explains the current group; the simple topology reuses the table
  // row text, while the complex one has group-level copy for its merged rows.
  const groupKey = layout === "complex" ? `topology.demo.groups.complex.${step + 1}` : null;
  const noteLabel = groupKey ? t(`${groupKey}.label`) : row(group[0], "name");
  const noteWhere = groupKey ? t(`${groupKey}.where`) : row(group[0], "where");
  const noteDoes = groupKey ? t(`${groupKey}.does`) : row(group[0], "does");

  const columns: ColumnsType<Setting> = [
    { title: "#", key: "n", width: 48, render: (_, s) => <span className="net-topo-num">{s.n}</span> },
    {
      title: t("topology.columns.setting"),
      key: "setting",
      className: "net-topo-setting",
      render: (_, s) => <span><span className={`net-topo-tag lane-${s.lane}`}>{t(`topology.kind.${s.kind}`)}</span>{row(s.n, "name")}</span>,
    },
    { title: t("topology.columns.where"), key: "where", render: (_, s) => <Typography.Text type="secondary">{row(s.n, "where")}</Typography.Text> },
    { title: t("topology.columns.does"), key: "does", render: (_, s) => row(s.n, "does") },
    { title: t("topology.columns.not"), key: "not", render: (_, s) => <span className="net-topo-not">{row(s.n, "not")}</span> },
  ];

  const Diagram = layout === "simple" ? SimpleDiagram : ComplexDiagram;
  return (
    <Card title={t("topology.title")}>
      <div className="net-topo">
        <Typography.Text type="secondary">{t("topology.description")}</Typography.Text>
        <div className="net-topo-toolbar">
          <Segmented<Layout>
            aria-label={t("topology.title")}
            value={layout}
            // Switching topology stops playback and rewinds to its first story,
            // but keeps the demo open so the other diagram can be walked too.
            onChange={(value) => { setLayout(value); light(null); setStep(0); setPlaying(false); }}
            options={[
              { value: "simple", label: t("topology.simple.tab") },
              { value: "complex", label: t("topology.complex.tab") },
            ]}
          />
          <div className="net-topo-legend" aria-label={t("topology.legend.title")}>
            {LEGEND.map((item) => (
              <span key={item.key} className={`net-topo-key lane-${item.lane}`}>
                <span className={`net-topo-swatch${item.dashed ? " dash" : ""}`} />
                {t(`topology.legend.${item.key}`)}
              </span>
            ))}
          </div>
          <div className="net-topo-demo-controls" role="group" aria-label={t("topology.demo.title")}>
            {!demo ? (
              <Button variant="tertiary" size="sm" leadingIcon={ConsoleIcon.play} className="net-topo-demo-start"
                onClick={() => { setStep(0); setDemo(true); }}>
                {t("topology.demo.start")}
              </Button>
            ) : (
              <>
                <Button iconOnly variant="tertiary" size="sm" aria-label={t("topology.demo.prev")} onClick={() => changeStep(-1)}>
                  <ConsoleIcon.chevronLeft />
                </Button>
                <Button iconOnly variant="tertiary" size="sm" aria-label={t(playing ? "topology.demo.pause" : "topology.demo.play")}
                  onClick={() => setPlaying((current) => !current)}>
                  {playing ? <ConsoleIcon.pause /> : <ConsoleIcon.play />}
                </Button>
                <Button iconOnly variant="tertiary" size="sm" aria-label={t("topology.demo.next")} onClick={() => changeStep(1)}>
                  <ConsoleIcon.chevronRight />
                </Button>
                <span className="net-topo-demo-dots" aria-hidden="true">
                  {groups.map((_, index) => <i key={index} className={index === step ? "on" : undefined} />)}
                </span>
                <Button variant="tertiary" size="sm" leadingIcon={ConsoleIcon.close}
                  className="net-topo-demo-exit" onClick={stopDemo}>
                  {t("topology.demo.exit")}
                </Button>
              </>
            )}
          </div>
        </div>
        <div>
          <Typography.Title level={5} style={{ marginTop: 0 }}>{t(`topology.${layout}.heading`)}</Typography.Title>
          <Typography.Text type="secondary">{t(`topology.${layout}.summary`)}</Typography.Text>
        </div>
        <div className="net-topo-diagram">
          <Diagram t={t} lit={lit} light={light} litRefs={litRefs} flow={flowRefs} />
        </div>
        {demoRefs.length > 0 && (
          <div className="net-topo-demo-note" aria-live="polite">
            <span className="net-topo-num">{group.map(circleNum).join("")}</span>
            <span>{noteLabel}</span>
            <span className="net-topo-demo-note-detail">
              <b>{t("topology.demo.whereLabel")}</b>{noteWhere}
              <b>{t("topology.demo.doesLabel")}</b>{noteDoes}
            </span>
          </div>
        )}
        <Table<Setting>
          rowKey="n"
          size="small"
          pagination={false}
          columns={columns}
          dataSource={SETTINGS[layout]}
          scroll={{ x: 760 }}
          rowClassName={(s) => (litRefs.includes(refOf(layout, s.n)) ? "net-topo-lit" : "")}
          onRow={(s) => ({
            tabIndex: 0,
            onMouseEnter: () => { if (!demo) light(refOf(layout, s.n)); },
            onMouseLeave: () => { if (!demo) light(null); },
            onFocus: () => { if (!demo) light(refOf(layout, s.n)); },
            onBlur: () => { if (!demo) light(null); },
          }) as HTMLAttributes<HTMLElement>}
        />
      </div>
    </Card>
  );
}

export default function NetworkTopologyGuide() {
  const { t } = useTranslation("networks");
  return (
    <>
      <PageHeader title={t("topology.guide")} parents={[<Link to="/networks">{t("title")}</Link>]} />
      <TopologyExamples />
    </>
  );
}
