ALTER TABLE "help_case" DROP CONSTRAINT "help_case_status_check";
ALTER TABLE "help_case" ADD CONSTRAINT "help_case_status_check" CHECK ("status" = ANY (ARRAY['open', 'waiting', 'closed']));
