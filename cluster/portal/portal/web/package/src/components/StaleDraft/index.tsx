import { Alert, Button } from "@mantine/core";
import { IconAlertTriangle } from "@tabler/icons-react";

const StaleDraft = (props: { isStale: boolean; onReset: () => void }) => {
  if (!props.isStale) return null;

  return (
    <Alert
      color="yellow"
      icon={<IconAlertTriangle size={16} />}
      title="This configuration was changed elsewhere"
    >
      <p>Your unsaved changes are kept. Saving them replaces the new version.</p>
      <Button
        mt="xs"
        size="compact-sm"
        variant="default"
        onClick={props.onReset}
      >
        Load the new version
      </Button>
    </Alert>
  );
};

export default StaleDraft;
