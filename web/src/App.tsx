import { useEffect } from "react";
import { AppShell } from "./components/layout/AppShell";
import { ConnectorsPage } from "./features/connectors/ConnectorsPage";
import { InboxPage } from "./features/inbox/InboxPage";
import { JobsPage } from "./features/jobs/JobsPage";
import { OverviewPage } from "./features/overview/OverviewPage";
import { RulesPage } from "./features/rules/RulesPage";
import { StreamPage } from "./features/stream/StreamPage";
import { useDashboardStore } from "./stores/useDashboardStore";

export default function App() {
  const init = useDashboardStore((s) => s.init);
  const currentPage = useDashboardStore((s) => s.currentPage);

  useEffect(() => init(), [init]);

  return (
    <AppShell>
      {currentPage === "overview" && <OverviewPage />}
      {currentPage === "inbox" && <InboxPage />}
      {currentPage === "stream" && <StreamPage />}
      {currentPage === "jobs" && <JobsPage />}
      {currentPage === "rules" && <RulesPage />}
      {currentPage === "connectors" && <ConnectorsPage />}
    </AppShell>
  );
}
