import Empty from "@/components/Empty";
import LaunchWorkspace from "@/components/LaunchWorkspace";
import Meta from "@/components/Meta";
import PageHeader from "@/components/PageHeader";
import { Panel } from "@/components/Panel";
import QueryBoundary from "@/components/QueryBoundary";
import { isNotFound } from "@/pages/Agent/utils";
import { getClientWorkspace } from "@/utils/client";
import { getResourceRef, getShortName } from "@/utils/pb";
import { Button, Select, Stack } from "@mantine/core";
import * as WsPB from "@octelium/apis/main/cordiumv1";
import { GetOptions } from "@octelium/apis/main/metav1";
import { IconZoomExclamation } from "@tabler/icons-react";
import { useQuery } from "@tanstack/react-query";
import { Link, useSearchParams } from "react-router-dom";

const Page = () => {
  const [searchParams, setSearchParams] = useSearchParams();
  const templateName = searchParams.get("template");
  const spaceName = searchParams.get("space");

  const qrySpaces = useQuery({
    queryKey: ["workspace/listSpace", "all"],
    queryFn: () => {
      const { response } = getClientWorkspace().listSpace(
        WsPB.ListSpaceOptions.create({ common: { itemsPerPage: 500 } }),
      );
      return response;
    },
  });

  const qryTemplate = useQuery({
    queryKey: ["workspace/getTemplate", templateName],
    queryFn: () => {
      const { response } = getClientWorkspace().getTemplate(
        GetOptions.create({ name: templateName! }),
      );
      return response;
    },
    enabled: !!templateName,
    retry: (count, err) => !isNotFound(err) && count < 1,
  });

  const spaces = qrySpaces.data?.items ?? [];
  const resolvedSpaceName =
    qryTemplate.data?.status?.spaceRef?.name ??
    spaceName ??
    spaces.find((x) => x.metadata!.name.startsWith("default."))?.metadata
      ?.name ??
    spaces.at(0)?.metadata?.name ??
    null;

  const listedSpace = spaces.find(
    (x) => x.metadata!.name === resolvedSpaceName,
  );
  const doGetSpace =
    qrySpaces.isSuccess &&
    (!templateName || qryTemplate.isSuccess) &&
    !!resolvedSpaceName &&
    !listedSpace;

  const qrySpace = useQuery({
    queryKey: ["workspace/getSpace", resolvedSpaceName],
    queryFn: () => {
      const { response } = getClientWorkspace().getSpace(
        GetOptions.create({ name: resolvedSpaceName! }),
      );
      return response;
    },
    enabled: doGetSpace,
    retry: (count, err) => !isNotFound(err) && count < 1,
  });

  const space = listedSpace ?? (doGetSpace ? qrySpace.data : undefined);
  const options = space && !listedSpace ? [space, ...spaces] : spaces;

  const missing =
    templateName && isNotFound(qryTemplate.error)
      ? "Template"
      : doGetSpace && isNotFound(qrySpace.error)
        ? "Space"
        : undefined;

  return (
    <>
      <Meta title="New workspace" />
      <PageHeader
        title="New workspace"
        crumbs={[
          { label: "Workspaces", to: "/workspaces" },
          { label: "New" },
        ]}
        description="Workspaces are always created from a Template, which supplies the image, repository and runtime defaults."
        actions={
          !templateName && options.length > 1 ? (
            <Select
              w={240}
              label="Space"
              placeholder="Select a Space"
              searchable
              allowDeselect={false}
              data={options.map((x) => ({
                value: x.metadata!.name,
                label: x.metadata!.displayName || getShortName(x),
              }))}
              value={space?.metadata?.name ?? null}
              onChange={(v) =>
                setSearchParams(v ? { space: v } : {}, { replace: true })
              }
            />
          ) : undefined
        }
      />

      {missing ? (
        <Panel>
          <Empty
            title={`${missing} not found`}
            description="It does not exist or you do not have access to it."
            icon={<IconZoomExclamation size={22} />}
            action={
              <Button
                component={Link}
                to="/workspaces/create"
                variant="default"
              >
                Use another {missing}
              </Button>
            }
          />
        </Panel>
      ) : (
        <QueryBoundary
          query={[
            qrySpaces,
            ...(templateName ? [qryTemplate] : []),
            ...(doGetSpace ? [qrySpace] : []),
          ]}
        >
          <Stack gap="lg">
            {space && (
              <LaunchWorkspace
                key={space.metadata!.uid}
                spaceRef={getResourceRef(space)}
                templateRef={
                  qryTemplate.data
                    ? getResourceRef(qryTemplate.data)
                    : undefined
                }
              />
            )}
          </Stack>
        </QueryBoundary>
      )}
    </>
  );
};

export default Page;
