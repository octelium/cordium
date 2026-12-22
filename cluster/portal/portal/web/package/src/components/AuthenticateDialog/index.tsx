import { getAuthenticatorURL, queryClient } from "@/utils";
import {
  dismissAuthenticate,
  openAuthenticate,
  useAuthenticatePath,
} from "@/utils/authenticate";
import { Button, Group, Modal, Stack, Text } from "@mantine/core";

const AuthenticateDialog = () => {
  const path = useAuthenticatePath();

  return (
    <Modal
      opened={!!path}
      onClose={dismissAuthenticate}
      size="md"
      title="Verify your identity"
      withCloseButton={false}
      closeOnEscape={false}
      onKeyDown={(event) => {
        if (event.key === "Escape") dismissAuthenticate();
      }}
      attributes={{ content: { "data-mantine-stop-propagation": "true" } }}
      zIndex={300}
    >
      <Stack gap="md">
        <Text size="sm" c="dimmed">
          You need to use one of your Authenticators before you can continue.
        </Text>
        <Text size="sm" c="dimmed">
          This opens in a new tab. Come back here when you are done and try again.
        </Text>

        <Group justify="flex-end" gap="sm">
          <Button
            variant="default"
            size="sm"
            onClick={dismissAuthenticate}
            data-mantine-stop-propagation="true"
          >
            Cancel
          </Button>
          <Button
            size="sm"
            onClick={() =>
              openAuthenticate(queryClient, getAuthenticatorURL(path!))
            }
            data-mantine-stop-propagation="true"
            data-autofocus
          >
            Continue
          </Button>
        </Group>
      </Stack>
    </Modal>
  );
};

export default AuthenticateDialog;
