/*
 * Copyright Consensys Incorporated
 *
 * This file is dual-licensed under either the MIT license or Apache License 2.0.
 * See the LICENSE-MIT and LICENSE-APACHE files in the repository root for details.
 *
 * SPDX-License-Identifier: MIT OR Apache-2.0
 */
package lineth.sequencer.txselection;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;
import static org.mockito.Mockito.mock;
import static org.mockito.Mockito.verify;
import static org.mockito.Mockito.when;

import java.util.List;
import org.hyperledger.besu.datatypes.PendingTransaction;
import org.hyperledger.besu.plugin.data.ProcessableBlockHeader;
import org.hyperledger.besu.plugin.services.txselection.BlockTransactionSelectionService;
import org.hyperledger.besu.plugin.services.txselection.PluginTransactionSelector;
import org.hyperledger.besu.plugin.services.txselection.PluginTransactionSelectorFactory;
import org.hyperledger.besu.plugin.services.txselection.SelectorsStateManager;
import org.junit.jupiter.api.Test;

class ForwardingTransactionSelectorFactoryTest {
  private final ForwardingTransactionSelectorFactory forwarder =
      new ForwardingTransactionSelectorFactory("TestFactory");
  private final PluginTransactionSelectorFactory target =
      mock(PluginTransactionSelectorFactory.class);
  private final ProcessableBlockHeader header = mock(ProcessableBlockHeader.class);
  private final SelectorsStateManager stateManager = mock(SelectorsStateManager.class);

  @Test
  void createReachesTheTarget() {
    final PluginTransactionSelector selector = mock(PluginTransactionSelector.class);
    when(target.create(header, stateManager)).thenReturn(selector);
    forwarder.setTarget(target);

    assertThat(forwarder.create(header, stateManager)).isSameAs(selector);
  }

  @Test
  void selectPendingTransactionsReachesTheTarget() {
    final BlockTransactionSelectionService selectionService =
        mock(BlockTransactionSelectionService.class);
    final List<PendingTransaction> candidates = List.of(mock(PendingTransaction.class));
    forwarder.setTarget(target);

    forwarder.selectPendingTransactions(selectionService, header, candidates);

    verify(target).selectPendingTransactions(selectionService, header, candidates);
  }

  @Test
  void failsWithTheFactoryNameBeforeTheTargetIsSet() {
    assertThatThrownBy(() -> forwarder.create(header, stateManager))
        .isInstanceOf(IllegalStateException.class)
        .hasMessageContaining("TestFactory");
    assertThatThrownBy(
            () ->
                forwarder.selectPendingTransactions(
                    mock(BlockTransactionSelectionService.class), header, List.of()))
        .isInstanceOf(IllegalStateException.class)
        .hasMessageContaining("TestFactory");
  }
}
