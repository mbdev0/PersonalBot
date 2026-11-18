package decoder

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/mr-tron/base58"

	"personal_bot/backend/app/pumpfun_idl"
	"personal_bot/backend/internal/core/constants"
	"personal_bot/backend/internal/solana/monitoring/models"

	"personal_bot/backend/pkg/logger"
)

func DecryptTransactionNotificationForCoin(transaction models.TransactionNotification, sendIPFSRequest bool) *models.Coin {

	coin, err := getCreatedCoinWithBuyData(transaction)

	if err != nil {
		return nil
	}

	if sendIPFSRequest {
		ipfsData, err := getIPFSData(coin.CoinData.IpfsUrl)
		if err != nil {
			logger.Error("Error getting IPFS data - IpfsUrl: ", coin.CoinData.IpfsUrl, " ", err)
			return nil
		}
		coin.IPFSData = *ipfsData
	}

	coin.CoinData.Signature = transaction.Params.Result.Signature

	return &coin
}

func getCreatedCoinWithBuyData(transaction models.TransactionNotification) (models.Coin, error) {
	var coin models.Coin
	var createTransactionFound bool
	var devHoldingAmount float64

	instructions := transaction.Params.Result.Transaction.TransactionDetails.Message.Instructions
	for _, instruction := range instructions {
		if len(instruction.Data) < 8 {
			continue
		}

		if instruction.ProgramId != constants.PumpFunProgram {
			continue
		}

		instructionData, err := base58.Decode(instruction.Data)
		if err != nil {
			logger.Error("Error decoding instruction data", err)
			continue
		}

		discriminator := instructionData[:8]
		isCreateInstruction := bytes.Equal(discriminator, constants.CreateInstructionDiscriminator[:]) || bytes.Equal(discriminator, constants.CreateV2InstructionDiscriminator[:])
		isBuyInstruction := bytes.Equal(discriminator, constants.BuyInstructionDiscriminator[:])

		if isCreateInstruction {
			coin, err = createCoinFromInstruction(instruction, instructionData)
			if err != nil {
				logger.Error("Error creating coin from instruction", err)
				continue
			}
			createTransactionFound = true
		} else if isBuyInstruction {
			devHoldingAmount, err = ExtractBuyAmountFromBuyInstruction(instructionData)
			if err != nil {
				logger.Error("Error extracting buy amount from buy instruction", err)
				continue
			}
		}
	}

	if !createTransactionFound {
		return coin, errors.New("create instruction is not found")
	}

	coin.CoinData.DevHoldingAmount = devHoldingAmount
	return coin, nil
}

func createCoinFromInstruction(instruction models.Instruction, instructionData []byte) (models.Coin, error) {
	coin := models.Coin{}

	discriminator := instructionData[:8]
	createVersion := ""
	if bytes.Equal(discriminator, constants.CreateInstructionDiscriminator[:]) {
		createVersion = "create"
	} else if bytes.Equal(discriminator, constants.CreateV2InstructionDiscriminator[:]) {
		createVersion = "create_v2"
	}

	decodedInstruction, err := decodeCreateInstruction(instructionData)
	if err != nil {
		logger.Error("Error decoding create instruction ", err)
		return coin, err
	}
	updateCoinFromDecodedInstruction(&coin, decodedInstruction)
	err = assignCoinAddresses(&coin, instruction, createVersion)
	if err != nil {
		return coin, err
	}

	return coin, nil
}

func assignCoinAddresses(coin *models.Coin, instruction models.Instruction, createVersion string) error {
	createAccountIDL := pumpfun_idl.GetIdlMap()[createVersion].AccountMap

	need := func(name string) (string, error) {

		i, ok := createAccountIDL[name]
		if !ok || i >= len(instruction.Accounts) {
			return "", fmt.Errorf("create instruction has %d accounts, %q needs index %d", len(instruction.Accounts), name, i)
		}
		return instruction.Accounts[i], nil
	}

	var err error
	if coin.CoinData.TokenAddr, err = need("mint"); err != nil {
		return err
	}
	if coin.CoinData.CreatorAddr, err = need("user"); err != nil {
		return err
	}
	coin.CoinData.BondingCurveAddr, err = need("bonding_curve")
	return err
}

func getIPFSData(ipfsURL string) (*models.IPFS, error) {
	resp, err := http.Get(ipfsURL)
	if err != nil {
		return nil, fmt.Errorf("failed to make HTTP request: %w", err)
	}
	defer func(Body io.ReadCloser) {
		err := Body.Close()
		if err != nil {
			logger.Error(err.Error())
			return
		}
	}(resp.Body)

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status code: %d", resp.StatusCode)
	}

	var ipfsData models.IPFS
	if err := json.NewDecoder(resp.Body).Decode(&ipfsData); err != nil {
		return nil, fmt.Errorf("failed to decode JSON: %w", err)
	}

	return &ipfsData, nil
}
