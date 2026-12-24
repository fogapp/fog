// The home-network group in the standing column, for an app whose fog.yaml
// says one of its processes does more with a place on the household's own
// network (homeNetwork): a single switch. On, fog asks the router for an
// address for that process, approves it and redeploys the app onto it;
// nobody picks an address or edits the spec (docs/lan-and-devices.md).

import { useMutation } from "@tanstack/react-query";
import { post, type AppDetail as AppDetailT, type HomeNetworkState } from "../../api";
import { errorText } from "../../components/Async";
import Toggle from "../../components/Toggle";
import { Group } from "./cockpit";

export function HomeNetworkGroup({ name, detail, gap, onSaved }: {
  name: string; detail: AppDetailT; gap: string; onSaved: () => Promise<unknown>;
}) {
  const state = detail.homeNetwork;
  const change = useMutation({
    mutationFn: (on: boolean) => post<HomeNetworkState>(`/api/apps/${name}/home-network`, { on }),
    onSuccess: () => onSaved(),
  });
  if (!state) return null;
  // While the change is on its way the switch shows where it is going.
  const on = change.isPending ? !!change.variables : state.on;
  return (
    <Group title="Home network" gap={gap}>
      <Toggle checked={on} disabled={change.isPending} onChange={(next) => change.mutate(next)}
        label="Find things on the home network" className="text-cell text-ink" />
      {state.why && <p className="mt-2 text-hint text-ink-muted">{state.why}</p>}
      {state.on && !change.isPending && (
        <p className="mt-2 text-hint text-ink">
          {state.address
            ? <>On the home network at <span className="font-mono">{state.address}</span>, an address your router gave it.</>
            : "Asking your router for an address — it joins the home network once the deploy finishes."}
        </p>
      )}
      <p className="mt-2 text-hint text-ink-muted">
        There it can see and talk to every device on your network, outside the walls fog keeps between apps.
      </p>
      {change.isError && <p className="mt-2 text-xs text-warn">{errorText(change.error, "Couldn't change it")}</p>}
    </Group>
  );
}
