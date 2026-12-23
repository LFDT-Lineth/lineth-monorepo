/*
 * Copyright Consensys Incorporated
 *
 * This file is dual-licensed under either the MIT license or Apache License 2.0.
 * See the LICENSE-MIT and LICENSE-APACHE files in the repository root for details.
 *
 * SPDX-License-Identifier: MIT OR Apache-2.0
 */
package lineth.sequencer.txpoolvalidation;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;
import static org.mockito.Mockito.mock;
import static org.mockito.Mockito.when;

import org.hyperledger.besu.plugin.services.txvalidator.PluginTransactionPoolValidator;
import org.hyperledger.besu.plugin.services.txvalidator.PluginTransactionPoolValidatorFactory;
import org.junit.jupiter.api.Test;

class ForwardingTransactionPoolValidatorFactoryTest {
  private final ForwardingTransactionPoolValidatorFactory forwarder =
      new ForwardingTransactionPoolValidatorFactory("TestFactory");

  @Test
  void createTransactionValidatorReachesTheTarget() {
    final PluginTransactionPoolValidatorFactory target =
        mock(PluginTransactionPoolValidatorFactory.class);
    final PluginTransactionPoolValidator validator = mock(PluginTransactionPoolValidator.class);
    when(target.createTransactionValidator()).thenReturn(validator);
    forwarder.setTarget(target);

    assertThat(forwarder.createTransactionValidator()).isSameAs(validator);
  }

  @Test
  void failsWithTheFactoryNameBeforeTheTargetIsSet() {
    assertThatThrownBy(forwarder::createTransactionValidator)
        .isInstanceOf(IllegalStateException.class)
        .hasMessageContaining("TestFactory");
  }
}
