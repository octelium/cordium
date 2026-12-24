import ConfirmAction from "@/components/ConfirmAction";
import Facts, { Fact } from "@/components/Facts";
import Panel, { PanelBody, PanelFooter, PanelHeader } from "@/components/Panel";
import SpecEditor from "@/components/SpecEditor";
import StaleDraft from "@/components/StaleDraft";
import { useContextSpace } from "@/pages/Spaces/utils";
import { onError } from "@/utils";
import { getClientWorkspace } from "@/utils/client";
import { useDraft } from "@/utils/hooks/draft";
import { getPathSpace, invalidateTemplate, invalidateTemplates } from "@/utils/octelium";
import { getResourceRef, getShortName } from "@/utils/pb";
import { Button, Stack } from "@mantine/core";
import { notifications } from "@mantine/notifications";
import * as WsPB from "@octelium/apis/main/cordiumv1";
import { DeleteOptions } from "@octelium/apis/main/metav1";
import { IconAlertTriangle, IconTrash } from "@tabler/icons-react";
import { useMutation } from "@tanstack/react-query";
import * as React from "react";
import { useNavigate } from "react-router-dom";

const SettingsForm = (props: { data: WsPB.Template; space: WsPB.Space }) => {
  const { data, space } = props;
  const client = getClientWorkspace();
  const navigate = useNavigate();

  const { req, setReq, reset, onSaved, isStale } = useDraft(data);

  const mutationUpdate = useMutation({
    mutationFn: async () => {
      const { response } = await client.updateTemplate(req!);
      return response;
    },
    onSuccess: (response) => {
      onSaved(response);
      invalidateTemplate(response);
      notifications.show({ color: "green", message: "Template updated" });
    },
    onError,
  });

  const mutationDelete = useMutation({
    mutationFn: async () => {
      await client.deleteTemplate(
        DeleteOptions.create({ uid: data!.metadata!.uid }),
      );
    },
    onSuccess: () => {
      invalidateTemplates();
      notifications.show({ color: "green", message: "Template deleted" });
      navigate(`${getPathSpace(space!)}/templates`);
    },
    onError,
  });


  return (
    <Stack gap="lg">
      <StaleDraft isStale={isStale} onReset={reset} />

      <Panel>
        <PanelHeader
          title="Configuration"
          description="Changes apply to Workspaces created from this Template afterwards; existing Workspaces keep their own spec."
        />
        <PanelBody>
          <SpecEditor
            kind="Template"
            item={req}
            spaceRef={getResourceRef(space)}
            onChange={(next) => setReq(next as WsPB.Template)}
          />
        </PanelBody>
        <PanelFooter>
          <Button variant="default" onClick={reset}>
            Reset
          </Button>
          <Button
            loading={mutationUpdate.isPending}
            onClick={() => mutationUpdate.mutate()}
          >
            Save changes
          </Button>
        </PanelFooter>
      </Panel>

      <Panel className="border-hue-rose-line">
        <PanelHeader
          icon={<IconAlertTriangle size={16} />}
          title="Danger zone"
          description="Deleting a Template does not delete Workspaces already created from it."
        />
        <PanelBody>
          <ConfirmAction
            triggerLabel="Delete Template"
            triggerIcon={<IconTrash size={14} />}
            size="sm"
            title="Delete this Template?"
            confirmLabel="Delete Template"
            description="New Workspaces can no longer be created from it. This cannot be undone."
            details={
              <Facts>
                <Fact label="Name">
                  <span className="font-mono">{getShortName(data)}</span>
                </Fact>
                <Fact label="Space">
                  <span className="font-mono">{getShortName(space)}</span>
                </Fact>
              </Facts>
            }
            loading={mutationDelete.isPending}
            onConfirm={() => mutationDelete.mutate()}
          />
        </PanelBody>
      </Panel>
    </Stack>
  );
};

const Page = () => {
  const ctx = useContextSpace();
  const data = ctx.template.data;
  const space = ctx.space.data;

  if (!data || !space) return null;

  return (
    <SettingsForm
      key={data.metadata!.uid}
      data={data}
      space={space}
    />
  );
};

export default Page;
