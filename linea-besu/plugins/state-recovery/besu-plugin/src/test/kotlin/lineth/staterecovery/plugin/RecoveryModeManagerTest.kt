@file:Suppress("DEPRECATION")

package lineth.staterecovery.plugin

import lineth.staterecovery.RecoveryStatusPersistence
import org.assertj.core.api.Assertions.assertThat
import org.hyperledger.besu.plugin.services.mining.MiningService
import org.hyperledger.besu.plugin.services.p2p.P2PService
import org.hyperledger.besu.plugin.services.sync.SynchronizationService
import org.junit.jupiter.api.Test
import org.mockito.kotlin.mock
import org.mockito.kotlin.never
import org.mockito.kotlin.verify

class RecoveryModeManagerTest {
  private val synchronizationService = mock<SynchronizationService>()
  private val p2pService = mock<P2PService>()
  private val miningService = mock<MiningService>()

  @Test
  fun `refreshHead switches to recovery mode when the fresh head reaches the target`() {
    val manager = manager(headBlockNumber = 90uL, targetBlockNumber = 100uL)
    verify(synchronizationService, never()).stop()

    // blocks imported before the listener was subscribed: the head is now one below the target
    manager.refreshHead(99uL)

    assertThat(manager.headBlockNumber).isEqualTo(99uL)
    verify(synchronizationService).stop()
    verify(p2pService).disableDiscovery()
    verify(miningService).stop()
  }

  @Test
  fun `refreshHead ignores a head below the one already seen and stays out of recovery mode below the target`() {
    val manager = manager(headBlockNumber = 90uL, targetBlockNumber = 100uL)

    manager.refreshHead(80uL)

    assertThat(manager.headBlockNumber).isEqualTo(90uL)
    verify(synchronizationService, never()).stop()
    verify(miningService, never()).stop()
  }

  private fun manager(
    headBlockNumber: ULong,
    targetBlockNumber: ULong?,
  ): RecoveryModeManager =
    RecoveryModeManager(
      synchronizationService = synchronizationService,
      p2pService = p2pService,
      miningService = miningService,
      recoveryStatePersistence = persistence(targetBlockNumber),
      headBlockNumber = headBlockNumber,
    )

  private fun persistence(target: ULong?): RecoveryStatusPersistence =
    object : RecoveryStatusPersistence {
      private var value = target

      override fun saveRecoveryStartBlockNumber(recoveryStartBlockNumber: ULong) {
        value = recoveryStartBlockNumber
      }

      override fun getRecoveryStartBlockNumber(): ULong? = value
    }
}
