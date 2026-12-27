import { FeedbackHost } from "./ui-kit/feedback";
import { Button } from "@/components/ui/button";
import { Tooltip } from "@/components/ui/tooltip";
import { SidebarProvider } from "@/components/ui/sidebar";
import AppSidebar from "./app/AppSidebar";
import ConsoleBanners from "./app/ConsoleBanners";
import ConsoleManifestWait from "./app/ConsoleManifestWait";
import { ConsoleIcon } from "./ui-kit/consoleIcons";

const AssistantIcon = ConsoleIcon.assistant;
import UpdateNotice from "./components/UpdateNotice";
import NoticeBell from "./components/NoticeBell";
import AssistantPanel from "./assistant/AssistantPanel";
import { AssistantProvider, useAssistant } from "./assistant/AssistantContext";
import { Navigate, Route, Routes, useLocation } from "react-router-dom";
import { lazy, Suspense, useState } from "react";
import { useTranslation } from "react-i18next";
import SessionBoundary from "./components/SessionBoundary";
import UserMenu from "./components/UserMenu";
import TenantSwitcher from "./components/TenantSwitcher";
import { TenantProvider } from "./components/tenantContext";
import AppErrorBoundary from "./components/AppErrorBoundary";
import LanguageSwitcher from "./components/LanguageSwitcher";
import ThemeSwitcher from "./components/ThemeSwitcher";
import { Spinner } from "./ui-kit/Spinner";
import { BrandMark, useBranding, useDocumentBranding } from "./branding";
import { extensionRoutes } from "./extensions";
import { ExtensionHeaderItems, ExtensionRoutePage } from "./extensions/shell";
import "./pages/evaluations/agenticWorkload.css";
import "./pages/inferenceTemplateFlat.css";
import "./pages/networks/topology/networkTopology.css";
import "./pages/inferenceTemplateOrganizationCatalog.css";
import "./components/detail/detailDrawer.css";
import "./pages/nodes/nodeDetail.css";
import "./pages/dashboard.css";
import "./pages/scheduling/scheduling.css";
import "./pages/batches/batches.css";
import "./pages/scheduling/heatmap.css";
import "./pages/playground/playground.css";
// Pages are route chunks, not part of the console frame: opening /models must
// not download the playground editor or the monitoring charts. The frame
// itself (shell, sidebar, session, assistant) stays in the entry chunk.
const NodesPage = lazy(() => import("./pages/NodesPage"));
const DashboardPage = lazy(() => import("./pages/DashboardPage"));
const MonitorPage = lazy(() => import("./pages/monitor/MonitorPage"));
const ServiceMonitorPage = lazy(() => import("./pages/monitor/ServiceMonitorPage"));
const AnalyticsPage = lazy(() => import("./pages/analytics/AnalyticsPage"));
const ModelsPage = lazy(() => import("./pages/ModelsPage"));
const InferenceTemplatesPage = lazy(() => import("./pages/InferenceTemplatesPage"));
const InferenceTemplateDetailPage = lazy(() => import("./pages/InferenceTemplateDetailPage"));
const DeployPage = lazy(() => import("./pages/DeployPage"));
const DeploymentsPage = lazy(() => import("./pages/DeploymentsPage"));
const SchedulingPage = lazy(() => import("./pages/SchedulingPage"));
const BatchesPage = lazy(() => import("./pages/BatchesPage"));
const EvaluationsPage = lazy(() => import("./pages/EvaluationsPage"));
const EvaluationDetailPage = lazy(() => import("./pages/evaluations/EvaluationDetailPage"));
const EvaluationComparePage = lazy(() => import("./pages/evaluations/EvaluationComparePage"));
const APIKeysPage = lazy(() => import("./pages/APIKeysPage"));
const CloudProvidersPage = lazy(() => import("./pages/CloudProvidersPage"));
const SettingsPage = lazy(() => import("./pages/SettingsPage"));
const TenantManagementPage = lazy(() => import("./pages/TenantManagementPage"));
const LogsPage = lazy(() => import("./pages/LogsPage"));
const NotFoundPage = lazy(() => import("./pages/NotFoundPage"));
const ImagesPage = lazy(() => import("./pages/ImagesPage"));
const StoragePage = lazy(() => import("./pages/StoragePage"));
const StorageDetailRedirect = lazy(() => import("./pages/storage/storageLinks").then(m => ({ default: m.StorageDetailRedirect })));
const NetworksPage = lazy(() => import("./pages/networks/NetworksPage"));
const NetworkTopologyGuide = lazy(() => import("./pages/networks/topology/NetworkTopologyGuide"));
const NetworkDetailRedirect = lazy(() => import("./pages/networks/networkLinks").then(m => ({ default: m.NetworkDetailRedirect })));
const GPUPage = lazy(() => import("./pages/GPUPage"));
const TerminalPage = lazy(() => import("./pages/TerminalPage"));
const PlaygroundPage = lazy(() => import("./pages/playground/PlaygroundPage"));

// One boundary covers both the terminal route and every page under the shell.
function PageLoading() {
  const { t } = useTranslation("common");
  return <div className="app-page"><Spinner label={t("consoleExtension.loading")} /></div>;
}

export default function App() {
  return (
    <>
      <FeedbackHost />
      {/* Only the playground's sign-out helper is needed here; import it on
          use so the conversation store stays with the playground chunk. */}
      <SessionBoundary onLogout={() => import("./pages/playground/conversations/useConversations").then(m => m.signOutPlayground())}>
        {(logout) => <AppErrorBoundary>
          <Suspense fallback={<PageLoading />}>
            <Routes>
              <Route path="/login" element={<Navigate to="/dashboard" replace />} />
              {/* The terminal uses the full viewport and shares the session gate. */}
              <Route path="/nodes/:uuid/terminal" element={<TerminalPage />} />
              <Route path="*" element={<AuthenticatedShell onLogout={logout} />} />
            </Routes>
          </Suspense>
        </AppErrorBoundary>}
      </SessionBoundary>
    </>
  );
}

/** Sends the old /ai-store/ai-model address to /models, keeping its query (?detail=). */
function ModelsAlias() {
  const { search } = useLocation();
  return <Navigate replace to={`/models${search}`} />;
}

function AuthenticatedShell({ onLogout }: { onLogout: () => Promise<void> }) {
  const branding = useBranding();
  useDocumentBranding(branding);
  const [navCollapsed, setNavCollapsed] = useState(readNavCollapsed);
  const setNavOpen = (open: boolean) => {
    setNavCollapsed(!open);
    writeNavCollapsed(!open);
  };

  return (
    <TenantProvider>
    <AssistantProvider>
    <div className="app-shell">
      <header className="app-header">
        <div className="app-header-start">
          <Brand title={branding.consoleTitle} />
        </div>
        <div className="app-header-actions">
          <UpdateNotice />
          <NoticeBell />
          <ExtensionHeaderItems />
          <TenantSwitcher />
          <AssistantHeaderButton />
          <ThemeSwitcher light />
          <LanguageSwitcher light />
          <UserMenu onLogout={onLogout} />
        </div>
      </header>
      <SidebarProvider open={!navCollapsed} onOpenChange={setNavOpen} breakpointBehavior="collapse">
      <div className="app-body">
        <AppSidebar />
        <main className="app-content"><div className="app-page">
          <ConsoleBanners />
          <ConsoleManifestWait>
          <Routes>
            <Route path="/" element={<Navigate to="/dashboard" replace />} />
            <Route path="/login" element={<Navigate to="/dashboard" replace />} />
            <Route path="/dashboard" element={<DashboardPage />} />
            <Route path="/monitor" element={<MonitorPage />} />
            <Route path="/monitor/d/:id" element={<ServiceMonitorPage />} />
            <Route path="/analytics/:tab?" element={<AnalyticsPage />} />
            <Route path="/nodes" element={<NodesPage />} />
            <Route path="/gpus" element={<GPUPage />} />
            <Route path="/providers" element={<CloudProvidersPage />} />
            {/* The private cloud page became the external platforms list, opened on private clouds. */}
            <Route path="/zstack" element={<Navigate to="/providers?category=private_cloud" replace />} />
            {/* The Kubernetes page became part of the external platforms list, opened on what connects Kubernetes. */}
            <Route path="/kubernetes" element={<Navigate to="/providers?resource=kubernetes" replace />} />
            <Route path="/models" element={<ModelsPage />} />
			<Route path="/inference-templates" element={<InferenceTemplatesPage />} />
			<Route path="/inference-templates/*" element={<InferenceTemplateDetailPage />} />
            <Route path="/images" element={<ImagesPage />} />
            <Route path="/storage" element={<StoragePage />} />
            <Route path="/storage/:id" element={<StorageDetailRedirect />} />
            <Route path="/networks" element={<NetworksPage />} />
            <Route path="/networks/guide" element={<NetworkTopologyGuide />} />
            <Route path="/networks/:id" element={<NetworkDetailRedirect />} />
            {/* The old models address: same page, so the menu and its breadcrumb follow /models. */}
            <Route path="/ai-store/ai-model" element={<ModelsAlias />} />
            <Route path="/deploy" element={<DeployPage />} />
            <Route path="/deployments" element={<DeploymentsPage />} />
            <Route path="/scheduling" element={<SchedulingPage />} />
            <Route path="/batches" element={<BatchesPage />} />
            <Route path="/playground/*" element={<PlaygroundPage />} />
            <Route path="/evaluations" element={<EvaluationsPage />} />
			<Route path="/evaluations/compare" element={<EvaluationComparePage />} />
			<Route path="/evaluations/:id" element={<EvaluationDetailPage />} />
            <Route path="/apikeys" element={<APIKeysPage />} />
            <Route path="/logs" element={<LogsPage />} />
            <Route path="/settings" element={<SettingsPage />} />
            <Route path="/tenant" element={<TenantManagementPage />} />
            {/* Console extensions' pages (ui/src/extensions); none in the community build. */}
            {extensionRoutes().map((route) => (
              <Route key={route.path} path={route.path} element={<ExtensionRoutePage route={route} notFound={<NotFoundPage />} />} />
            ))}
            <Route path="*" element={<NotFoundPage />} />
          </Routes>
          </ConsoleManifestWait>
        </div></main>
      </div>
      </SidebarProvider>
      <AssistantPanel />
    </div>
    </AssistantProvider>
    </TenantProvider>
  );
}

// AssistantHeaderButton opens the resident assistant from any page (also ⌘I / Ctrl+I).
function AssistantHeaderButton() {
  const { t } = useTranslation("ai");
  const { open, setOpen } = useAssistant();
  return (
    <Tooltip content={t("panel.headerTooltip")}>
      {/* The one header button with a label and a hairline border (ui-guidelines 9.1b). */}
      <Button variant="secondary" size="md" leadingIcon={AssistantIcon} onClick={() => setOpen(!open)} aria-label={t("title")} aria-pressed={open}>
        <span className="app-header-user">{t("title")}</span>
      </Button>
    </Tooltip>
  );
}

// Brand is the logo, followed by the top bar title when one is set.
function Brand({ title = "" }: { title?: string }) {
  const { productName, logo } = useBranding();
  return (
    <div className="app-brand">
      <BrandMark logo={logo} label={productName} />
      {title && <span className="app-brand-sep" aria-hidden="true" />}
      {title && <span className="app-brand-name">{title}</span>}
    </div>
  );
}

// The collapsed menu is a per-browser preference, like the language.
const navCollapsedKey = "aiseed.navCollapsed";

function readNavCollapsed() {
  try {
    return localStorage.getItem(navCollapsedKey) === "1";
  } catch {
    return false;
  }
}

function writeNavCollapsed(collapsed: boolean) {
  try {
    localStorage.setItem(navCollapsedKey, collapsed ? "1" : "0");
  } catch {
    // Storage blocked: the choice lasts until reload.
  }
}
