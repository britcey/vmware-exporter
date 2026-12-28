package esxcli

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"strings"

	"github.com/vmware/govmomi/vim25"
	"github.com/vmware/govmomi/vim25/types"
)

func Run(ctx context.Context, client *vim25.Client, host types.ManagedObjectReference, command []string, arguments map[string]string) (interface{}, error) {

	//{
	res, err := GetHostMME(ctx, client, &host)
	if err != nil {

		return nil, err
	}

	request := ExecuteSoapRequest{
		This:     *res,
		Moid:     "ha-cli-handler-" + strings.Join(command[:len(command)-1], "-"),
		Method:   "vim.EsxCLI." + strings.Join(command, "."),
		Version:  "urn:vim25/5.0",
		Argument: ConfigArguments(arguments),
	}

	x, err := ExecuteSoap(ctx, client, &request)
	if err != nil {
		return nil, err
	}

	response, err := soapResponse(x)
	if err != nil {
		return nil, err
	}

	//}

	//This remains here in case we need DTR :D
	/*	{
		req := RetrieveDynamicTypeManagerRequest{
			This: host,
		}

		res, err := RetrieveDynamicTypeManager(ctx, client, &req)
		if err != nil {
			fmt.Printf("error: %s\n", err)
			//return nil, err
		}

		dtm := res.Returnval

		fmt.Printf("dtm: %s\n", dtm)
	} */

	return response, nil
}

func ConfigArguments(args map[string]string) []ReflectManagedMethodExecuterSoapArgument {

	var sargs []ReflectManagedMethodExecuterSoapArgument

	for argname, argvalue := range args {

		sargs = append(sargs, ReflectManagedMethodExecuterSoapArgument{Name: argname, Val: fmt.Sprintf("<%s>%s</%s>", argname, argvalue, argname)})
	}

	return sargs

}

func GetHostMME(ctx context.Context, client *vim25.Client, host *types.ManagedObjectReference) (*types.ManagedObjectReference, error) {

	req := RetrieveManagedMethodExecuterRequest{
		This: *host,
	}

	//{
	res, err := RetrieveManagedMethodExecuter(ctx, client, &req)
	if err != nil {

		return &types.ManagedObjectReference{}, err
	}
	if res == nil || res.Returnval == nil {
		return &types.ManagedObjectReference{}, errors.New("host has no managed method executer")
	}

	return &res.Returnval.ManagedObjectReference, nil
}

func soapResponse(res *ExecuteSoapResponse) (string, error) {
	if res == nil || res.Returnval == nil {
		return "", errors.New("soap response has no return value")
	}
	if fault := res.Returnval.Fault; fault != nil {
		return "", fmt.Errorf("soap fault: %s", fault.FaultMsg)
	}
	return res.Returnval.Response, nil
}

func GetSOAP(ctx context.Context, client *vim25.Client, request *ExecuteSoapRequest, data interface{}) error {
	res, err := ExecuteSoap(ctx, client, request)
	if err != nil {
		return fmt.Errorf("error executing soap request: %s", err)
	}

	response, err := soapResponse(res)
	if err != nil {
		return err
	}

	err = xml.Unmarshal([]byte(response), &data)
	if err != nil {
		return fmt.Errorf("error unmarshalling xml: %s", err)
	}

	return nil
}
