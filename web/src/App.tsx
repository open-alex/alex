import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { Route, Switch } from "wouter";
import { Panes } from "@/components/shell/PaneStage";
import { onOwnerPage } from "@/api/webAccess";
import { Shell } from "@/shell/Shell";
import { AutomationsPage } from "@/pages/AutomationsPage";
import { ChannelsPage } from "@/pages/ChannelsPage";
import { ChatPage } from "@/pages/ChatPage";
import { RepositoriesPage } from "@/pages/RepositoriesPage";
import { ProjectsPage } from "@/pages/ProjectsPage";
import { MissionsPage } from "@/pages/MissionsPage";
import { ModelsPage } from "@/pages/ModelsPage";
import { NodeDetailPage } from "@/pages/NodeDetailPage";
import { NodesPage } from "@/pages/NodesPage";
import { ProgressPage } from "@/pages/ProgressPage";
import { OutsidePage } from "@/pages/OutsidePage";
import { OverviewPage } from "@/pages/OverviewPage";
import { ProfileEditor } from "@/pages/ProfileEditor";
import { ProfilesPage } from "@/pages/ProfilesPage";
import { KnowledgePage } from "@/pages/KnowledgePage";
import { SettingsPage } from "@/pages/SettingsPage";
import { ResultsPage } from "@/pages/ResultsPage";
import { HealthPage } from "@/pages/health/HealthPage";
import { TelemetryPage } from "@/pages/TelemetryPage";

const queryClient = new QueryClient({
  defaultOptions: {
    // 网络回来时，本人的页面由 useHubEvents 重新接上，接上以后整份重读，不用各读各的。
    queries: { staleTime: 2000, retry: 1, refetchOnReconnect: () => !onOwnerPage() },
    // 断网时马上报错。默认会先攒着，等网络恢复再执行，那时页面上已经是别的对话。
    mutations: { networkMode: "always" },
  },
});
// 能不能连上 Alex 就看它，没有网络也照问。等到超时的不再等一遍，要早点告诉本人。
queryClient.setQueryDefaults(["status"], { networkMode: "always", retry: (n, e) => n < 1 && e.name !== "TimeoutError" });

export function App() {
  return (
    <QueryClientProvider client={queryClient}>
      <Shell>
        <Switch>
          <Route path="/" component={OverviewPage} />
          <Route path="/progress" component={ProgressPage} />
          <Route path="/c/*?"><Panes><ChatPage /></Panes></Route>
          <Route path="/repositories" component={RepositoriesPage} />
          <Route path="/projects" component={ProjectsPage} />
          <Route path="/projects/:projectId" component={ProjectsPage} />
          <Route path="/results" component={ResultsPage} />
          <Route path="/results/:resultId" component={ResultsPage} />
          <Route path="/missions" component={MissionsPage} />
          <Route path="/missions/:missionId" component={MissionsPage} />
          <Route path="/automations" component={AutomationsPage} />
          <Route path="/channels" component={ChannelsPage} />
          <Route path="/profiles" component={ProfilesPage} />
          <Route path="/profiles/:profileId" component={ProfileEditor} />
          <Route path="/nodes" component={NodesPage} />
          <Route path="/nodes/:nodeId" component={NodeDetailPage} />
          <Route path="/nodes/:nodeId/sessions/:source/:sessionId" component={OutsidePage} />
          <Route path="/models" component={ModelsPage} />
          <Route path="/knowledge" component={KnowledgePage} />
          <Route path="/settings" component={SettingsPage} />
          <Route path="/health" component={HealthPage} />
          <Route path="/telemetry" component={TelemetryPage} />
          <Route component={OverviewPage} />
        </Switch>
      </Shell>
    </QueryClientProvider>
  );
}
