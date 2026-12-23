/*
 * Copyright Consensys Incorporated
 *
 * This file is dual-licensed under either the MIT license or Apache License 2.0.
 * See the LICENSE-MIT and LICENSE-APACHE files in the repository root for details.
 *
 * SPDX-License-Identifier: MIT OR Apache-2.0
 */
package lineth.sequencer.txselection;

import static java.util.Objects.requireNonNull;

import java.util.List;
import org.hyperledger.besu.datatypes.PendingTransaction;
import org.hyperledger.besu.plugin.data.ProcessableBlockHeader;
import org.hyperledger.besu.plugin.services.txselection.BlockTransactionSelectionService;
import org.hyperledger.besu.plugin.services.txselection.PluginTransactionSelector;
import org.hyperledger.besu.plugin.services.txselection.PluginTransactionSelectorFactory;
import org.hyperledger.besu.plugin.services.txselection.SelectorsStateManager;

/**
 * The factory object handed to Besu during registration, forwarding to the real factory once the
 * plugin's start phase has built it.
 *
 * <p>Besu accepts a selector factory only while plugins register, but the Linea factory is built
 * from services that exist only from the start phase. Besu consults the factory per block being
 * built, after every plugin has started, so the target is set before the first use; a call before
 * that is a lifecycle error and fails with a message naming the factory.
 *
 * <p>Every method of {@link PluginTransactionSelectorFactory} has a no-op default, so each one is
 * forwarded explicitly: a missed override would silently drop the target's behaviour.
 */
public final class ForwardingTransactionSelectorFactory
    implements PluginTransactionSelectorFactory {
  private final String targetName;
  private volatile PluginTransactionSelectorFactory target;

  /**
   * Creates a forwarder with no target yet.
   *
   * @param targetName the name of the factory the forwarder stands for, used in the error message
   */
  public ForwardingTransactionSelectorFactory(final String targetName) {
    this.targetName = requireNonNull(targetName);
  }

  /**
   * Sets the factory every call is forwarded to. Called from the plugin's start phase.
   *
   * @param target the real factory
   */
  public void setTarget(final PluginTransactionSelectorFactory target) {
    this.target = requireNonNull(target);
  }

  @Override
  @Deprecated(forRemoval = true)
  @SuppressWarnings("removal")
  public PluginTransactionSelector create(final SelectorsStateManager selectorsStateManager) {
    return target().create(selectorsStateManager);
  }

  @Override
  public PluginTransactionSelector create(
      final ProcessableBlockHeader pendingBlockHeader,
      final SelectorsStateManager selectorsStateManager) {
    return target().create(pendingBlockHeader, selectorsStateManager);
  }

  @Override
  public void selectPendingTransactions(
      final BlockTransactionSelectionService blockTransactionSelectionService,
      final ProcessableBlockHeader pendingBlockHeader,
      final List<? extends PendingTransaction> candidatePendingTransactions) {
    target()
        .selectPendingTransactions(
            blockTransactionSelectionService, pendingBlockHeader, candidatePendingTransactions);
  }

  private PluginTransactionSelectorFactory target() {
    final PluginTransactionSelectorFactory current = target;
    if (current == null) {
      throw new IllegalStateException(
          targetName + " was used before the plugin's start phase provided it");
    }
    return current;
  }
}
