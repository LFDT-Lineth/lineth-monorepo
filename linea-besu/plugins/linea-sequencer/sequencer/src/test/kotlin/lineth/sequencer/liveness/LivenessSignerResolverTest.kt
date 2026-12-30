/*
 * This file is dual-licensed under either the MIT license or Apache License 2.0.
 * See the LICENSE-MIT and LICENSE-APACHE files in the repository root for details.
 *
 * SPDX-License-Identifier: MIT OR Apache-2.0
 */
package lineth.sequencer.liveness

import linea.crypto.Secp256k1Signature
import lineth.config.LineaLivenessServiceConfiguration
import lineth.config.LineaLivenessServiceConfiguration.SignerType
import lineth.signing.SignerService
import org.assertj.core.api.Assertions.assertThat
import org.assertj.core.api.Assertions.assertThatThrownBy
import org.hyperledger.besu.plugin.StartContext
import org.hyperledger.besu.plugin.StartService
import org.hyperledger.besu.plugin.services.BesuService
import org.junit.jupiter.api.Test
import org.web3j.crypto.ECKeyPair
import org.web3j.crypto.Keys
import org.web3j.utils.Numeric
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.math.BigInteger
import java.util.Optional

class LivenessSignerResolverTest {
  @Test
  fun `rejects missing custom signer service`() {
    val context = FakeStartContext()

    assertThatThrownBy {
      LivenessSignerResolver(context).resolve(customConfig(SIGNER_ADDRESS))
    }
      .isInstanceOf(IllegalStateException::class.java)
      .hasMessageContaining("No SignerService")
  }

  @Test
  fun `rejects signer address mismatch`() {
    val context = contextPublishing(signer(PUBLIC_KEY))

    assertThatThrownBy {
      LivenessSignerResolver(context)
        .resolve(customConfig("0x0000000000000000000000000000000000000000"))
    }
      .isInstanceOf(IllegalArgumentException::class.java)
      .hasMessageContaining("Configured liveness signer address does not match CUSTOM signer")
  }

  @Test
  fun `rejects non-canonical public key encoding`() {
    val context = contextPublishing(signer(ByteArray(65)))

    assertThatThrownBy {
      LivenessSignerResolver(context).resolve(customConfig(SIGNER_ADDRESS))
    }
      .isInstanceOf(IllegalArgumentException::class.java)
      .hasMessageContaining("must be 64-byte secp256k1 coordinates")
      .hasMessageContaining("got 65 bytes")
  }

  @Test
  fun `resolves custom signer when address matches public key`() {
    val expectedSigner = signer(PUBLIC_KEY)
    val context = contextPublishing(expectedSigner)

    assertThat(
      LivenessSignerResolver(context).resolve(customConfig(SIGNER_ADDRESS)),
    )
      .isSameAs(expectedSigner)
  }

  private fun customConfig(address: String): LineaLivenessServiceConfiguration =
    LineaLivenessServiceConfiguration.builder()
      .signerType(SignerType.CUSTOM)
      .signerAddress(address)
      .build()

  private fun contextPublishing(
    signer: SignerService,
  ): StartContext =
    FakeStartContext()
      .withPluginService(
        SignerService::class.java,
        signer,
      )

  private fun signer(publicKey: ByteArray): SignerService =
    object : SignerService {
      override fun publicKey(): ByteArray = publicKey.clone()

      override fun sign(bytes: ByteArray): SafeFuture<Secp256k1Signature> =
        SafeFuture.failedFuture(UnsupportedOperationException())
    }

  /** A start-phase context that offers plugin-provided services only. */
  private class FakeStartContext : StartContext {
    private val pluginServices = mutableMapOf<Class<*>, BesuService>()

    fun <T : BesuService> withPluginService(
      serviceType: Class<T>,
      service: T,
    ): FakeStartContext = apply { pluginServices[serviceType] = service }

    override fun <T : StartService> getBesuService(type: Class<T>): T =
      throw IllegalStateException("${type.simpleName} is not provided by this fake")

    override fun <T : BesuService> getPluginService(type: Class<T>): Optional<T> =
      Optional.ofNullable(pluginServices[type]).map(type::cast)
  }

  private companion object {
    val PUBLIC_KEY: ByteArray =
      Numeric.toBytesPadded(ECKeyPair.create(BigInteger.ONE).publicKey, 64)
    val SIGNER_ADDRESS: String =
      Numeric.prependHexPrefix(Keys.getAddress(BigInteger(1, PUBLIC_KEY)))
  }
}
