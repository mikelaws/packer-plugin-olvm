package olvm

import (
	"context"
	"fmt"

	"github.com/hashicorp/packer-plugin-sdk/multistep"
	"github.com/hashicorp/packer-plugin-sdk/packer"
	ovirtsdk4 "github.com/ovirt/go-ovirt/v4"
)

type stepCreateTemplateFromVM struct {
	Debug bool
}

func (s *stepCreateTemplateFromVM) Run(ctx context.Context, state multistep.StateBag) multistep.StepAction {
	config := state.Get("config").(*Config)
	ui := state.Get("ui").(packer.Ui)
	connWrapper := state.Get("connWrapper").(*ConnectionWrapper)

	vmID := state.Get("vm_id").(string)
	if vmID == "" {
		ui.Error("No VM ID found in state")
		return multistep.ActionHalt
	}

	// Check if the VM is stopped before creating template
	ui.Say("Checking VM status before creating template...")

	var vmResp *ovirtsdk4.VmServiceGetResponse
	err := connWrapper.ExecuteWithReconnect(func(conn *ovirtsdk4.Connection) error {
		var err error
		vmResp, err = conn.SystemService().
			VmsService().
			VmService(vmID).
			Get().
			Send()
		return err
	})

	if err != nil {
		err = fmt.Errorf("Error getting VM status: %s", err)
		ui.Error(err.Error())
		state.Put("error", err)
		return multistep.ActionHalt
	}

	vmStatus := string(vmResp.MustVm().MustStatus())
	ui.Message(fmt.Sprintf("Current VM status: %s", vmStatus))

	// Ensure VM is stopped before creating template
	if vmStatus != string(ovirtsdk4.VMSTATUS_DOWN) {
		err = fmt.Errorf("VM must be stopped before creating template. Current status: %s", vmStatus)
		ui.Error(err.Error())
		state.Put("error", err)
		return multistep.ActionHalt
	}

	// VM preparation (Cloud-Init reset, HA) is done in stepPrepareVMForTemplate, which runs after cleanup_interfaces
	ui.Say(fmt.Sprintf("Creating template '%s' from VM...", config.DestinationTemplateName))
	ui.Say(fmt.Sprintf("Template seal setting: %t", *config.TemplateSeal))

	// Get the Templates service
	var templatesService *ovirtsdk4.TemplatesService
	err = connWrapper.ExecuteWithReconnect(func(conn *ovirtsdk4.Connection) error {
		templatesService = conn.SystemService().TemplatesService()
		return nil
	})
	if err != nil {
		err = fmt.Errorf("Error getting templates service: %s", err)
		ui.Error(err.Error())
		state.Put("error", err)
		return multistep.ActionHalt
	}

	// Create template from VM
	templateBuilder := ovirtsdk4.NewTemplateBuilder().
		Name(config.DestinationTemplateName).
		Description(config.DestinationTemplateDescription)

	// Set the cluster
	clusterBuilder := ovirtsdk4.NewClusterBuilder().
		Name(config.Cluster)
	cluster, err := clusterBuilder.Build()
	if err != nil {
		err = fmt.Errorf("Error creating cluster object: %s", err)
		ui.Error(err.Error())
		state.Put("error", err)
		return multistep.ActionHalt
	}
	templateBuilder.Cluster(cluster)

	// Set the source VM
	vmBuilder := ovirtsdk4.NewVmBuilder().Id(vmID)
	templateBuilder.VmBuilder(vmBuilder)

	template, err := templateBuilder.Build()
	if err != nil {
		err = fmt.Errorf("Error creating template object: %s", err)
		ui.Error(err.Error())
		state.Put("error", err)
		return multistep.ActionHalt
	}

	// Create the template from the VM
	var templateResp *ovirtsdk4.TemplatesServiceAddResponse
	err = connWrapper.ExecuteWithReconnect(func(conn *ovirtsdk4.Connection) error {
		var err error
		templateResp, err = templatesService.Add().
			Template(template).
			Seal(*config.TemplateSeal).
			Send()
		return err
	})

	if err != nil {
		err = fmt.Errorf("Error creating template from VM: %s", err)
		ui.Error(err.Error())
		state.Put("error", err)
		return multistep.ActionHalt
	}

	// Get the created template
	createdTemplate, ok := templateResp.Template()
	if !ok {
		err = fmt.Errorf("No template returned from creation")
		ui.Error(err.Error())
		state.Put("error", err)
		return multistep.ActionHalt
	}

	templateID := createdTemplate.MustId()
	ui.Say(fmt.Sprintf("Template created with ID: %s", templateID))

	// Wait for template to reach OK state
	ui.Message(fmt.Sprintf("Waiting for template '%s' to reach OK state...", config.DestinationTemplateName))
	templateStateChange := StateChangeConf{
		Pending:   []string{"locked", "image_locked"},
		Target:    []string{"ok"},
		Refresh:   TemplateStateRefreshFuncWithWrapper(connWrapper, templateID),
		StepState: state,
	}
	if _, err := WaitForState(&templateStateChange); err != nil {
		err := fmt.Errorf("Error waiting for template (%s) to reach OK state: %s", templateID, err)
		state.Put("error", err)
		ui.Error(err.Error())
		return multistep.ActionHalt
	}

	// High Availability and Cloud-Init reset were applied to the VM in stepPrepareVMForTemplate; template inherits them
	ui.Say(fmt.Sprintf("Successfully created template '%s' (ID: %s)", config.DestinationTemplateName, templateID))

	// Store the template name and ID in state for potential use by other steps
	state.Put("template_name", config.DestinationTemplateName)
	state.Put("template_id", templateID)

	return multistep.ActionContinue
}

func (s *stepCreateTemplateFromVM) Cleanup(state multistep.StateBag) {
	// Nothing to cleanup for this step
}
