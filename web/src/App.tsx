import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { Route, Switch, useLocation } from "wouter";
import { Safe } from "@/components/Safe";
import { Panes } from "@/components/shell/PaneStage";
import { onOwnerPage } from "@/api/webAccess";
import { Shell } from "@/shell/Shell";
import { AutomationsPage } from "@/pages/AutomationsPage";
import { ChatPage } from "@/pages/ChatPage";
import { ProjectsPage } from "@/pages/ProjectsPage";
import { ItemsPage, OldProgress, OldResults } from "@/pages/ItemsPage";
import { NodesPage, RepositoriesMoved } from "@/pages/NodesPage";
import { OutsidePage } from "@/pages/OutsidePage";
import { OverviewPage } from "@/pages/OverviewPage";
import { DesktopPage } from "@/pages/DesktopPage";
import { DeviceBrowserPage } from "@/pages/DeviceBrowserPage";
import { TerminalPage } from "@/pages/TerminalPage";
import { KnowledgePage } from "@/pages/KnowledgePage";
import { MessagesPage, WasFeishu } from "@/pages/MessagesPage";
import { NowInSettings, SettingsPage } from "@/pages/SettingsPage";
import { OldTelemetry, RunPage } from "@/pages/health/RunPage";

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
        <Pages />
      </Shell>
    </QueryClientProvider>
  );
}

function Pages() {
  return (
    <Safe at={useLocation()[0]}>
      <Switch>
        <Route path="/" component={OverviewPage} />
        <Route path="/progress" component={OldProgress} />
        <Route path="/c/*?"><Panes><ChatPage /></Panes></Route>
        <Route path="/repositories" component={RepositoriesMoved} />
        <Route path="/projects" component={ProjectsPage} />
        <Route path="/projects/:projectId" component={ProjectsPage} />
        <Route path="/results/:id?" component={OldResults} />
        <Route path="/missions/:id?" component={ItemsPage} />
        <Route path="/messages" component={MessagesPage} />
        <Route path="/feishu" component={WasFeishu} />
        <Route path="/automations" component={AutomationsPage} />
        <Route path="/channels"><NowInSettings section="feishu" /></Route>
        <Route path="/profiles"><NowInSettings section="bots" /></Route>
        <Route path="/profiles/:profileId" component={SettingsPage} />
        <Route path="/nodes/:nodeId?" component={NodesPage} />
        <Route path="/nodes/:nodeId/desktop" component={DesktopPage} />
        <Route path="/nodes/:nodeId/browser" component={DeviceBrowserPage} />
        <Route path="/nodes/:nodeId/terminal/:terminalId?" component={TerminalPage} />
        <Route path="/nodes/:nodeId/sessions/:source/:sessionId" component={OutsidePage} />
        <Route path="/models"><NowInSettings section="tiers" /></Route>
        <Route path="/knowledge/:recordId?" component={KnowledgePage} />
        <Route path="/settings" component={SettingsPage} />
        <Route path="/health" component={RunPage} />
        <Route path="/telemetry" component={OldTelemetry} />
        <Route component={OverviewPage} />
      </Switch>
    </Safe>
  );
}
